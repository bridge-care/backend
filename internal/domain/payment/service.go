package payment

import (
	"context"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/platform/authz"
	"github.com/bridge-care/backend/internal/platform/config"
)

var (
	ErrInvalidSignature    = errors.New("invalid midtrans webhook signature")
	ErrGrossAmountMismatch = errors.New("gross_amount mismatch with order total_amount")
	ErrWebhookLockAcquire  = errors.New("concurrent webhook processing in progress")
	ErrValidation          = errors.New("invalid payment request payload")
)

type Service struct {
	repo    *Repository
	config  *config.Config
	redis   *redis.Client
	gateway SnapGateway
	audit   audit.Logger
}

func NewService(repo *Repository, cfg *config.Config, redisClient *redis.Client, gateways ...SnapGateway) *Service {
	var gw SnapGateway = NewMidtransSnapGateway(cfg)
	if len(gateways) > 0 && gateways[0] != nil {
		gw = gateways[0]
	}
	return &Service{
		repo:    repo,
		config:  cfg,
		redis:   redisClient,
		gateway: gw,
	}
}

func (s *Service) SetAuditLogger(a audit.Logger) {
	s.audit = a
}

func (s *Service) recordAudit(action, desc, entityID string, changes map[string]any) {
	if s.audit == nil {
		return
	}
	s.audit.RecordAsync(audit.Entry{
		ActorName: "MIDTRANS_WEBHOOK", UserRole: "SYSTEM", Action: action,
		Description: desc, EntityType: "PAYMENT", EntityID: entityID, Changes: changes,
	})
}

func (s *Service) VerifySignature(orderID, statusCode, grossAmount, signatureKey string) bool {
	if strings.TrimSpace(s.config.MidtransServerKey) == "" {
		return false
	}
	raw := orderID + statusCode + grossAmount + s.config.MidtransServerKey
	hash := sha512.Sum512([]byte(raw))
	expected := hex.EncodeToString(hash[:])
	provided := strings.ToLower(strings.TrimSpace(signatureKey))
	if len(expected) != len(provided) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(expected), []byte(provided)) == 1
}

func (s *Service) ProcessWebhook(ctx context.Context, payload *MidtransWebhookPayload) (*WebhookProcessingResult, error) {
	if !s.VerifySignature(payload.OrderID, payload.StatusCode, payload.GrossAmount, payload.SignatureKey) {
		return nil, ErrInvalidSignature
	}
	amount, err := decimal.NewFromString(strings.TrimSpace(payload.GrossAmount))
	if err != nil {
		return nil, fmt.Errorf("%w: invalid gross_amount format", ErrValidation)
	}

	token, err := s.acquireWebhookMutex(ctx, payload.OrderID)
	if err != nil {
		return nil, err
	}
	defer s.releaseWebhookMutex(ctx, payload.OrderID, token)

	return s.applyWebhookTx(ctx, payload, amount)
}

func (s *Service) applyWebhookTx(ctx context.Context, payload *MidtransWebhookPayload, amount decimal.Decimal) (*WebhookProcessingResult, error) {
	tx, err := s.repo.BeginTx(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin webhook tx error: %w", err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	p, err := s.repo.LockPaymentByOrderIDTx(ctx, tx, payload.OrderID)
	if err != nil {
		return nil, err
	}
	if !amount.Equal(p.GrossAmount) {
		return nil, ErrGrossAmountMismatch
	}
	targetAmount, err := s.repo.GetTargetAuthoritativeAmountTx(ctx, tx, p)
	if err != nil {
		return nil, err
	}
	if !amount.Equal(targetAmount) {
		return nil, ErrGrossAmountMismatch
	}
	if cur := strings.TrimSpace(payload.Currency); cur != "" && !strings.EqualFold(cur, strings.TrimSpace(p.Currency)) {
		return nil, fmt.Errorf("%w: currency mismatch", ErrValidation)
	}

	txStatus := strings.ToLower(strings.TrimSpace(payload.TransactionStatus))
	payloadBytes, _ := json.Marshal(payload)
	hashRaw := sha512.Sum512(payloadBytes)
	payloadHash := hex.EncodeToString(hashRaw[:])

	isNew, err := s.repo.InsertWebhookEventIfNewTx(ctx, tx, payload.OrderID, txStatus, payloadHash, payloadBytes)
	if err != nil {
		return nil, err
	}
	if !isNew {
		_ = tx.Commit(ctx)
		return &WebhookProcessingResult{OrderID: payload.OrderID, Action: "NOOP_DUPLICATE_EVENT_IGNORED", Status: p.TransactionStatus}, nil
	}
	if isIgnoredTransition(p.TransactionStatus, txStatus) {
		_ = tx.Commit(ctx)
		return &WebhookProcessingResult{OrderID: payload.OrderID, Action: "NOOP_DUPLICATE_EVENT_IGNORED", Status: p.TransactionStatus}, nil
	}

	res, slotInfo, err := s.mutatePaymentStateTx(ctx, tx, p, payload, txStatus, amount)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit webhook tx error: %w", err)
	}
	if slotInfo != nil {
		s.releaseOwnedBookingSlotLocks(ctx, slotInfo.providerID, *p.BookingID, slotInfo.start, slotInfo.end)
	}
	return res, nil
}

type bookingSlotWindow struct {
	providerID uuid.UUID
	start      time.Time
	end        time.Time
}

func isIgnoredTransition(currentStatus, nextEvent string) bool {
	if currentStatus == "REFUND" || currentStatus == "CHARGEBACK" {
		return true
	}
	if currentStatus == "SETTLEMENT" || currentStatus == "CAPTURE" {
		return nextEvent != "refund" && nextEvent != "chargeback"
	}
	return false
}

func (s *Service) mutatePaymentStateTx(ctx context.Context, tx pgx.Tx, p *Payment, payload *MidtransWebhookPayload, txStatus string, amount decimal.Decimal) (*WebhookProcessingResult, *bookingSlotWindow, error) {
	statusCode := strings.TrimSpace(payload.StatusCode)
	fraudStatus := strings.ToLower(strings.TrimSpace(payload.FraudStatus))
	if txStatus == "settlement" {
		if statusCode != "200" {
			return &WebhookProcessingResult{OrderID: payload.OrderID, Action: "STATUS_UPDATED", Status: p.TransactionStatus}, nil, nil
		}
		return s.handleSettlementTx(ctx, tx, p, payload, amount)
	}
	if txStatus == "capture" {
		switch {
		case statusCode == "200" && fraudStatus == "accept":
			return s.handleSettlementTx(ctx, tx, p, payload, amount)
		case fraudStatus == "deny":
			txStatus = "deny"
		default:
			return &WebhookProcessingResult{OrderID: payload.OrderID, Action: "STATUS_UPDATED", Status: "PENDING"}, nil, nil
		}
	}

	mapped := mapGatewayStatus(txStatus)
	if err := s.repo.UpdatePaymentStatusTx(ctx, tx, p.OrderID, mapped, payload.PaymentType, nil); err != nil {
		return nil, nil, err
	}

	var slotInfo *bookingSlotWindow
	if txStatus == "expire" || txStatus == "cancel" || txStatus == "deny" {
		targetStatus := "CANCELLED"
		if txStatus == "expire" {
			targetStatus = "EXPIRED"
		}
		if err := s.repo.CancelOrExpireTargetPendingTx(ctx, tx, p, targetStatus); err != nil {
			return nil, nil, err
		}
		slotInfo = s.loadBookingSlotInfo(ctx, tx, p)
	}
	return &WebhookProcessingResult{OrderID: payload.OrderID, Action: "STATUS_UPDATED", Status: mapped}, slotInfo, nil
}

func (s *Service) handleSettlementTx(ctx context.Context, tx pgx.Tx, p *Payment, payload *MidtransWebhookPayload, amount decimal.Decimal) (*WebhookProcessingResult, *bookingSlotWindow, error) {
	now := time.Now().UTC()
	confirmed, err := s.repo.ConfirmTargetPendingTx(ctx, tx, p)
	if err != nil && !errors.Is(err, ErrSlotOverlapConflict) {
		return nil, nil, err
	}
	if err != nil || !confirmed {
		if err := s.repo.MarkTargetRequiresRefundTx(ctx, tx, p); err != nil {
			return nil, nil, err
		}
		if err := s.repo.UpdatePaymentStatusTx(ctx, tx, p.OrderID, "SETTLEMENT", payload.PaymentType, &now); err != nil {
			return nil, nil, err
		}
		if err := s.repo.AppendChainedLedgerTx(
			ctx, tx, &p.ID, p.OrderID, "CREDIT", amount,
			"LATE_SETTLEMENT_OVERLAP_REFUND", "Late settlement or slot conflict requires manual refund",
		); err != nil {
			return nil, nil, err
		}
		s.recordAudit("PAYMENT_REQUIRES_REFUND", fmt.Sprintf("Pembayaran pesanan %s senilai Rp %s memicu kompensasi REQUIRES_REFUND", p.OrderID, amount.StringFixed(2)), p.OrderID, map[string]any{"amount": amount})
		return &WebhookProcessingResult{
			OrderID: payload.OrderID,
			Action:  "MUTATION_REQUIRES_REFUND",
			Status:  "REQUIRES_REFUND",
			Reason:  "SLOT_OVERLAPPED_DURING_LATE_SETTLEMENT",
		}, nil, nil
	}

	if err := s.repo.UpdatePaymentStatusTx(ctx, tx, p.OrderID, "SETTLEMENT", payload.PaymentType, &now); err != nil {
		return nil, nil, err
	}
	if err := s.repo.AppendChainedLedgerTx(ctx, tx, &p.ID, p.OrderID, "CREDIT", amount, "PAYMENT_SETTLEMENT", "Payment settled via webhook"); err != nil {
		return nil, nil, err
	}
	s.recordAudit("PAYMENT_SETTLED", audit.FormatPaymentSettled("Pelanggan", amount, p.OrderID), p.OrderID, map[string]any{"amount": amount, "payment_type": payload.PaymentType})
	slotInfo := s.loadBookingSlotInfo(ctx, tx, p)
	return &WebhookProcessingResult{OrderID: payload.OrderID, Action: "MUTATION_APPLIED", Status: "CONFIRMED"}, slotInfo, nil
}

func (s *Service) loadBookingSlotInfo(ctx context.Context, tx pgx.Tx, p *Payment) *bookingSlotWindow {
	if p.BookingID == nil {
		return nil
	}
	provID, st, en, err := s.repo.GetBookingSlotPeriodTx(ctx, tx, *p.BookingID)
	if err != nil {
		return nil
	}
	return &bookingSlotWindow{providerID: provID, start: st, end: en}
}

func (s *Service) CreateSnapTransaction(ctx context.Context, req *CreateSnapTokenRequest) (*CreateSnapTokenResponse, error) {
	req.GrossAmount = req.GrossAmount.Round(0)
	if err := validateSnapRequest(req); err != nil {
		return nil, err
	}
	gwResp, err := s.gateway.CreateTransaction(ctx, req)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	p := &Payment{
		ID:                 uuid.New(),
		OrderID:            req.OrderID,
		BookingID:          req.BookingID,
		ConsultationID:     req.ConsultationID,
		AmbulanceRequestID: req.AmbulanceRequestID,
		GrossAmount:        req.GrossAmount,
		Currency:           "IDR",
		TransactionStatus:  "PENDING",
		PaymentToken:       &gwResp.Token,
		RedirectURL:        &gwResp.RedirectURL,
		ExpiryTime:         now.Add(15 * time.Minute),
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	if err := s.repo.CreatePayment(ctx, p); err != nil {
		return nil, err
	}
	return gwResp, nil
}

func (s *Service) ListPayments(ctx context.Context, sub authz.Subject, status string, serviceType string, page int, limit int) ([]PaymentOwnerInfo, int, error) {
	page, limit = normalizePagination(page, limit)
	filter := PaymentListFilter{
		Status:      strings.ToUpper(strings.TrimSpace(status)),
		ServiceType: strings.ToUpper(strings.TrimSpace(serviceType)),
		Page:        page,
		Limit:       limit,
	}
	switch sub.Role {
	case "ADMIN":
	case "PATIENT":
		filter.PatientID = &sub.UserID
	default:
		return nil, 0, authz.ErrAccessDenied
	}
	return s.repo.ListPayments(ctx, filter)
}

func (s *Service) GetPaymentAuthorized(ctx context.Context, sub authz.Subject, orderID string) (*PaymentOwnerInfo, error) {
	info, err := s.repo.GetPaymentWithOwnerByOrderID(ctx, orderID)
	if err != nil {
		return nil, err
	}
	if sub.Role == "ADMIN" {
		return info, nil
	}
	if sub.Role == "PATIENT" && info.PatientID == sub.UserID {
		return info, nil
	}
	return nil, authz.ErrAccessDenied
}

func validateSnapRequest(req *CreateSnapTokenRequest) error {
	if strings.TrimSpace(req.OrderID) == "" || req.GrossAmount.LessThanOrEqual(decimal.Zero) {
		return fmt.Errorf("%w: order_id and positive gross_amount are required", ErrValidation)
	}
	targets := 0
	if req.BookingID != nil {
		targets++
	}
	if req.ConsultationID != nil {
		targets++
	}
	if req.AmbulanceRequestID != nil {
		targets++
	}
	if targets != 1 {
		return fmt.Errorf("%w: exactly one target service ID is required", ErrValidation)
	}
	return nil
}

func mapGatewayStatus(txStatus string) string {
	switch txStatus {
	case "settlement":
		return "SETTLEMENT"
	case "capture":
		return "CAPTURE"
	case "deny":
		return "DENY"
	case "cancel":
		return "CANCEL"
	case "expire":
		return "EXPIRE"
	case "refund":
		return "REFUND"
	case "chargeback":
		return "CHARGEBACK"
	default:
		return "PENDING"
	}
}

func normalizePagination(page int, limit int) (int, int) {
	if page < 1 {
		page = 1
	}
	if limit < 1 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	return page, limit
}
