package payment

import (
	"context"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"

	paymentcontract "github.com/bridge-care/backend/internal/contracts/payment"
	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/platform/authz"
	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/ordersaga"
)

var (
	ErrInvalidSignature    = errors.New("invalid midtrans webhook signature")
	ErrGrossAmountMismatch = errors.New("gross_amount mismatch with order total_amount")
	ErrWebhookLockAcquire  = errors.New("concurrent webhook processing in progress")
	ErrValidation          = paymentcontract.ErrValidation
)

type Service struct {
	repo    *Repository
	config  *config.Config
	redis   *redis.Client
	gateway SnapGateway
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
	if cur := strings.TrimSpace(payload.Currency); cur != "" && !strings.EqualFold(cur, strings.TrimSpace(p.Currency)) {
		return nil, fmt.Errorf("%w: currency mismatch", ErrValidation)
	}

	txStatus := strings.ToLower(strings.TrimSpace(payload.TransactionStatus))
	if txStatus == "refund" && payload.RefundAmount != nil {
		refund, err := decimal.NewFromString(payload.RefundAmount.String())
		if err != nil || !refund.Equal(p.GrossAmount) {
			slog.Warn("payment_partial_refund_ignored", "order_id", p.OrderID)
			txStatus = "partial_refund"
		}
	}
	payloadBytes, _ := json.Marshal(payload)
	hashRaw := sha512.Sum512(payloadBytes)
	payloadHash := hex.EncodeToString(hashRaw[:])

	key := webhookStatusKey(txStatus, strings.TrimSpace(payload.StatusCode), strings.ToLower(strings.TrimSpace(payload.FraudStatus)))
	isNew, err := s.repo.InsertWebhookEventIfNewTx(ctx, tx, payload.OrderID, key, payloadHash, payloadBytes)
	if err != nil {
		return nil, err
	}
	if !isNew || txStatus == "partial_refund" || isIgnoredTransition(p.TransactionStatus, txStatus) {
		if err := tx.Commit(ctx); err != nil {
			return nil, err
		}
		return &WebhookProcessingResult{OrderID: payload.OrderID, Action: "NOOP_DUPLICATE_EVENT_IGNORED", Status: p.TransactionStatus}, nil
	}

	res, err := s.mutatePaymentStateTx(ctx, tx, p, payload, txStatus, amount)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit webhook tx error: %w", err)
	}

	return res, nil
}

func webhookStatusKey(status, code, fraud string) string {
	switch {
	case status == "settlement" && code != "200":
		return "settlement_rejected"
	case status == "capture" && (code != "200" || fraud != "accept"):
		if fraud == "deny" {
			return "capture_denied"
		}
		return "capture_pending"
	default:
		return status
	}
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

func (s *Service) mutatePaymentStateTx(ctx context.Context, tx pgx.Tx, p *Payment, payload *MidtransWebhookPayload, txStatus string, amount decimal.Decimal) (*WebhookProcessingResult, error) {
	statusCode := strings.TrimSpace(payload.StatusCode)
	fraudStatus := strings.ToLower(strings.TrimSpace(payload.FraudStatus))
	if txStatus == "settlement" || txStatus == "capture" && statusCode == "200" && fraudStatus == "accept" {
		if statusCode != "200" {
			return &WebhookProcessingResult{OrderID: p.OrderID, Action: "STATUS_UPDATED", Status: p.TransactionStatus}, nil
		}
		return s.handleSettlementTx(ctx, tx, p, payload, amount)
	}
	if txStatus == "capture" {
		if fraudStatus != "deny" {
			return &WebhookProcessingResult{OrderID: p.OrderID, Action: "STATUS_UPDATED", Status: p.TransactionStatus}, nil
		}
		txStatus = "deny"
	}

	mapped := mapGatewayStatus(txStatus)
	if mapped == "PENDING" && p.TransactionStatus != "PENDING" {
		return &WebhookProcessingResult{OrderID: p.OrderID, Action: "NOOP_DUPLICATE_EVENT_IGNORED", Status: p.TransactionStatus}, nil
	}
	if err := s.repo.UpdatePaymentStatusTx(ctx, tx, p.OrderID, mapped, payload.PaymentType, nil); err != nil {
		return nil, err
	}
	if (mapped == "REFUND" || mapped == "CHARGEBACK") && (p.TransactionStatus == "SETTLEMENT" || p.TransactionStatus == "CAPTURE") {
		code := "GATEWAY_REFUND"
		if mapped == "CHARGEBACK" {
			code = "GATEWAY_CHARGEBACK"
		}
		if _, err := s.recordReversal(ctx, tx, p, mapped, code, "Payment reversed via webhook", audit.Actor{Role: "SYSTEM"}); err != nil {
			return nil, err
		}
	}
	if mapped == "EXPIRE" || mapped == "CANCEL" || mapped == "DENY" {
		reason := "CANCELLED"
		if mapped == "EXPIRE" {
			reason = "EXPIRED"
		}
		if err := ordersaga.AppendPayment(ctx, tx, p.OrderID, ordersaga.Closed, ordersaga.Closure{Target: p.target(), Reason: reason}); err != nil {
			return nil, err
		}
	}
	return &WebhookProcessingResult{OrderID: p.OrderID, Action: "STATUS_UPDATED", Status: mapped}, nil
}

func (s *Service) handleSettlementTx(ctx context.Context, tx pgx.Tx, p *Payment, payload *MidtransWebhookPayload, amount decimal.Decimal) (*WebhookProcessingResult, error) {
	now := time.Now().UTC()
	if err := s.repo.UpdatePaymentStatusTx(ctx, tx, p.OrderID, "SETTLEMENT", payload.PaymentType, &now); err != nil {
		return nil, err
	}
	if err := s.repo.AppendChainedLedgerTx(ctx, tx, &p.ID, p.OrderID, "CREDIT", amount, "PAYMENT_SETTLEMENT", "Payment settled via webhook"); err != nil {
		return nil, err
	}
	event := ordersaga.Settlement{Target: p.target(), Amount: amount, At: now}
	if err := ordersaga.AppendPayment(ctx, tx, p.OrderID, ordersaga.Settled, event); err != nil {
		return nil, err
	}
	if err := audit.Append(ctx, tx, "payment", audit.Entry{UserRole: "SYSTEM", Action: "PAYMENT_SETTLED", EntityType: "PAYMENT", EntityID: p.OrderID, Changes: map[string]any{"amount": amount}}); err != nil {
		return nil, err
	}

	return &WebhookProcessingResult{OrderID: p.OrderID, Action: "SETTLEMENT_RECORDED", Status: "SETTLEMENT"}, nil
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

func validateSnapRequest(req *paymentcontract.CreateSnapTokenRequest) error {
	if strings.TrimSpace(req.OrderID) == "" || req.PatientID == uuid.Nil || req.GrossAmount.LessThanOrEqual(decimal.Zero) {
		return fmt.Errorf("%w: order_id, patient_id and positive gross_amount are required", ErrValidation)
	}
	if !req.GrossAmount.Equal(req.GrossAmount.Round(0)) {
		return fmt.Errorf("%w: gross_amount must be a whole number of rupiah", ErrValidation)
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
