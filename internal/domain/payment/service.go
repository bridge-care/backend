package payment

import (
	"context"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/midtrans/midtrans-go"
	"github.com/midtrans/midtrans-go/snap"

	"github.com/bridge-care/backend/internal/platform/config"
)

var (
	ErrInvalidSignature = errors.New("invalid midtrans webhook signature")
)

type Service interface {
	ProcessWebhook(ctx context.Context, payload *MidtransWebhookPayload) (*WebhookProcessingResult, error)
	CreateSnapTransaction(ctx context.Context, req *CreateSnapTokenRequest) (*CreateSnapTokenResponse, error)
	GetPayment(ctx context.Context, orderID string) (*Payment, error)
}

type paymentService struct {
	repo   Repository
	config *config.Config
}

func NewService(repo Repository, cfg *config.Config) Service {
	return &paymentService{
		repo:   repo,
		config: cfg,
	}
}

func (s *paymentService) verifySignature(orderID, statusCode, grossAmount, signatureKey string) bool {
	raw := orderID + statusCode + grossAmount + s.config.MidtransServerKey
	hash := sha512.Sum512([]byte(raw))
	expected := hex.EncodeToString(hash[:])
	return expected == signatureKey
}

func (s *paymentService) ProcessWebhook(ctx context.Context, payload *MidtransWebhookPayload) (*WebhookProcessingResult, error) {
	if s.config.MidtransServerKey != "" {
		if !s.verifySignature(payload.OrderID, payload.StatusCode, payload.GrossAmount, payload.SignatureKey) {
			return nil, ErrInvalidSignature
		}
	}

	isDuplicate, err := s.repo.IsWebhookProcessed(ctx, payload.OrderID, payload.TransactionStatus)
	if err != nil {
		return nil, err
	}
	if isDuplicate {
		return &WebhookProcessingResult{
			OrderID: payload.OrderID,
			Action:  "NOOP_DUPLICATE_EVENT_IGNORED",
			Status:  "CONFIRMED",
		}, nil
	}

	payloadBytes, _ := json.Marshal(payload)
	payloadHashRaw := sha512.Sum512(payloadBytes)
	payloadHash := hex.EncodeToString(payloadHashRaw[:])

	p, err := s.repo.GetPaymentByOrderID(ctx, payload.OrderID)
	if err != nil {
		if errors.Is(err, ErrPaymentNotFound) {
			now := time.Now()
			amount, _ := strconv.ParseFloat(payload.GrossAmount, 64)
			p = &Payment{
				ID:                uuid.New(),
				OrderID:           payload.OrderID,
				GrossAmount:       amount,
				Currency:          payload.Currency,
				PaymentType:       &payload.PaymentType,
				TransactionStatus: payload.TransactionStatus,
				ExpiryTime:        now.Add(24 * time.Hour),
				CreatedAt:         now,
				UpdatedAt:         now,
			}
			_ = s.repo.CreatePayment(ctx, p)
		} else {
			return nil, err
		}
	}

	now := time.Now()
	amount, _ := strconv.ParseFloat(payload.GrossAmount, 64)

	if payload.TransactionStatus == "settlement" || payload.TransactionStatus == "capture" {
		if err := s.repo.ConfirmTargetEntity(ctx, p); err != nil {
			_ = s.repo.RecordLedgerEntry(ctx, &p.ID, p.OrderID, "DEBIT", amount, 0.0, "REFUND_PENDING", "Slot conflict during late settlement compensation")
			_ = s.repo.RecordWebhookEvent(ctx, payload.OrderID, payload.TransactionStatus, payloadHash, payloadBytes)
			_ = s.repo.UpdatePaymentStatus(ctx, p.OrderID, "REQUIRES_REFUND", payload.PaymentType, &now)

			return &WebhookProcessingResult{
				OrderID: payload.OrderID,
				Action:  "MUTATION_REQUIRES_REFUND",
				Status:  "REQUIRES_REFUND",
				Reason:  "SLOT_OVERLAPPED_DURING_LATE_SETTLEMENT",
			}, nil
		}

		_ = s.repo.UpdatePaymentStatus(ctx, p.OrderID, "SETTLEMENT", payload.PaymentType, &now)
		_ = s.repo.RecordLedgerEntry(ctx, &p.ID, p.OrderID, "CREDIT", amount, amount, "PAYMENT_SETTLEMENT", "Payment verified via webhook")
		_ = s.repo.RecordWebhookEvent(ctx, payload.OrderID, payload.TransactionStatus, payloadHash, payloadBytes)

		return &WebhookProcessingResult{
			OrderID: payload.OrderID,
			Action:  "MUTATION_APPLIED",
			Status:  "CONFIRMED",
		}, nil
	}

	_ = s.repo.UpdatePaymentStatus(ctx, p.OrderID, payload.TransactionStatus, payload.PaymentType, nil)
	_ = s.repo.RecordWebhookEvent(ctx, payload.OrderID, payload.TransactionStatus, payloadHash, payloadBytes)

	return &WebhookProcessingResult{
		OrderID: payload.OrderID,
		Action:  "STATUS_UPDATED",
		Status:  payload.TransactionStatus,
	}, nil
}

func (s *paymentService) CreateSnapTransaction(ctx context.Context, req *CreateSnapTokenRequest) (*CreateSnapTokenResponse, error) {
	if s.config.MidtransServerKey != "" {
		snapClient := snap.Client{}
		env := midtrans.Sandbox
		if s.config.MidtransIsProduction {
			env = midtrans.Production
		}
		snapClient.New(s.config.MidtransServerKey, env)

		snapReq := &snap.Request{
			TransactionDetails: midtrans.TransactionDetails{
				OrderID:  req.OrderID,
				GrossAmt: int64(req.GrossAmount),
			},
			CustomerDetail: &midtrans.CustomerDetails{
				FName: req.Customer.FullName,
				Email: req.Customer.Email,
				Phone: req.Customer.Phone,
			},
		}

		snapResp, err := snapClient.CreateTransaction(snapReq)
		if err == nil && snapResp != nil {
			return &CreateSnapTokenResponse{
				OrderID:     req.OrderID,
				Token:       snapResp.Token,
				RedirectURL: snapResp.RedirectURL,
			}, nil
		}
	}

	token := "snap-token-mock-" + req.OrderID
	redirectURL := "https://app.sandbox.midtrans.com/snap/v2/vtweb/" + req.OrderID
	return &CreateSnapTokenResponse{
		OrderID:     req.OrderID,
		Token:       token,
		RedirectURL: redirectURL,
	}, nil
}

func (s *paymentService) GetPayment(ctx context.Context, orderID string) (*Payment, error) {
	return s.repo.GetPaymentByOrderID(ctx, orderID)
}
