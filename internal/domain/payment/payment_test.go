package payment

import (
	"context"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/platform/config"
)

type mockPaymentRepo struct {
	payments     map[string]*Payment
	webhooks     map[string]bool
	ledger       []string
	confirmed    bool
	confirmError error
	refundMarked bool
}

func (m *mockPaymentRepo) CreatePayment(ctx context.Context, p *Payment) error {
	m.payments[p.OrderID] = p
	return nil
}

func (m *mockPaymentRepo) GetPaymentByOrderID(ctx context.Context, orderID string) (*Payment, error) {
	if p, ok := m.payments[orderID]; ok {
		return p, nil
	}
	return nil, ErrPaymentNotFound
}

func (m *mockPaymentRepo) UpdatePaymentStatus(ctx context.Context, orderID string, status string, paymentType string, settlementTime *time.Time) error {
	if p, ok := m.payments[orderID]; ok {
		p.TransactionStatus = status
	}
	return nil
}

func (m *mockPaymentRepo) IsWebhookProcessed(ctx context.Context, orderID string, status string) (bool, error) {
	key := orderID + ":" + status
	return m.webhooks[key], nil
}

func (m *mockPaymentRepo) RecordWebhookEvent(ctx context.Context, orderID string, status string, payloadHash string, rawPayload []byte) error {
	key := orderID + ":" + status
	m.webhooks[key] = true
	return nil
}

func (m *mockPaymentRepo) RecordLedgerEntry(ctx context.Context, paymentID *uuid.UUID, orderID string, entryType string, amount decimal.Decimal, balanceAfter decimal.Decimal, reasonCode string, desc string) error {
	m.ledger = append(m.ledger, reasonCode)
	return nil
}

func (m *mockPaymentRepo) ConfirmTargetEntity(ctx context.Context, p *Payment) error {
	if m.confirmError != nil {
		return m.confirmError
	}
	m.confirmed = true
	return nil
}

func (m *mockPaymentRepo) MarkTargetRequiresRefund(ctx context.Context, p *Payment) error {
	m.refundMarked = true
	return nil
}

func (m *mockPaymentRepo) GetBookingSlotInfo(ctx context.Context, bookingID uuid.UUID) (uuid.UUID, time.Time, error) {
	return uuid.New(), time.Now(), nil
}

func TestVerifySignature(t *testing.T) {
	cfg := &config.Config{MidtransServerKey: "test-server-key"}
	repo := &mockPaymentRepo{
		payments: make(map[string]*Payment),
		webhooks: make(map[string]bool),
	}
	svc := NewService(repo, cfg, nil)

	orderID := "ORDER-TEST-001"
	statusCode := "200"
	grossAmount := "150000.00"

	hash := sha512.Sum512([]byte(orderID + statusCode + grossAmount + "test-server-key"))
	validSignature := hex.EncodeToString(hash[:])

	payload := &MidtransWebhookPayload{
		OrderID:           orderID,
		StatusCode:        statusCode,
		GrossAmount:       grossAmount,
		TransactionStatus: "settlement",
		SignatureKey:      validSignature,
	}

	result, err := svc.ProcessWebhook(context.Background(), payload)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if result.Action != "MUTATION_APPLIED" || result.Status != "CONFIRMED" {
		t.Fatalf("unexpected result: %+v", result)
	}

	dupResult, err := svc.ProcessWebhook(context.Background(), payload)
	if err != nil {
		t.Fatalf("unexpected error on duplicate: %v", err)
	}
	if dupResult.Action != "NOOP_DUPLICATE_EVENT_IGNORED" {
		t.Fatalf("expected duplicate event ignored, got %+v", dupResult)
	}
}

func TestInvalidSignature(t *testing.T) {
	cfg := &config.Config{MidtransServerKey: "test-server-key"}
	repo := &mockPaymentRepo{
		payments: make(map[string]*Payment),
		webhooks: make(map[string]bool),
	}
	svc := NewService(repo, cfg, nil)

	payload := &MidtransWebhookPayload{
		OrderID:           "ORDER-01",
		StatusCode:        "200",
		GrossAmount:       "10000.00",
		TransactionStatus: "settlement",
		SignatureKey:      "invalid-hash",
	}

	_, err := svc.ProcessWebhook(context.Background(), payload)
	if err != ErrInvalidSignature {
		t.Fatalf("expected ErrInvalidSignature, got %v", err)
	}
}

func TestGrossAmountMismatch(t *testing.T) {
	cfg := &config.Config{MidtransServerKey: "test-server-key"}
	pID := uuid.New()
	repo := &mockPaymentRepo{
		payments: map[string]*Payment{
			"ORDER-MISMATCH": {
				ID:                pID,
				OrderID:           "ORDER-MISMATCH",
				GrossAmount:       decimal.NewFromInt(200000),
				TransactionStatus: "PENDING",
			},
		},
		webhooks: make(map[string]bool),
	}
	svc := NewService(repo, cfg, nil)

	hash := sha512.Sum512([]byte("ORDER-MISMATCH" + "200" + "150000.00" + "test-server-key"))
	signature := hex.EncodeToString(hash[:])

	payload := &MidtransWebhookPayload{
		OrderID:           "ORDER-MISMATCH",
		StatusCode:        "200",
		GrossAmount:       "150000.00",
		TransactionStatus: "settlement",
		SignatureKey:      signature,
	}

	_, err := svc.ProcessWebhook(context.Background(), payload)
	if err != ErrGrossAmountMismatch {
		t.Fatalf("expected ErrGrossAmountMismatch, got %v", err)
	}
}

func TestSlotConflictTriggersRefundCompensation(t *testing.T) {
	cfg := &config.Config{MidtransServerKey: "test-server-key"}
	bID := uuid.New()
	repo := &mockPaymentRepo{
		payments: map[string]*Payment{
			"ORDER-CONFLICT": {
				ID:                uuid.New(),
				OrderID:           "ORDER-CONFLICT",
				BookingID:         &bID,
				GrossAmount:       decimal.NewFromInt(250000),
				TransactionStatus: "PENDING",
			},
		},
		webhooks:     make(map[string]bool),
		confirmError: errors.New("exclusion constraint violation"),
	}
	svc := NewService(repo, cfg, nil)

	hash := sha512.Sum512([]byte("ORDER-CONFLICT" + "200" + "250000.00" + "test-server-key"))
	signature := hex.EncodeToString(hash[:])

	payload := &MidtransWebhookPayload{
		OrderID:           "ORDER-CONFLICT",
		StatusCode:        "200",
		GrossAmount:       "250000.00",
		TransactionStatus: "settlement",
		SignatureKey:      signature,
	}

	res, err := svc.ProcessWebhook(context.Background(), payload)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Action != "MUTATION_REQUIRES_REFUND" || res.Status != "REQUIRES_REFUND" {
		t.Fatalf("expected MUTATION_REQUIRES_REFUND, got %+v", res)
	}
	if !repo.refundMarked {
		t.Fatalf("expected refundMarked to be true")
	}
	if len(repo.ledger) == 0 || repo.ledger[0] != "REFUND_PENDING" {
		t.Fatalf("expected REFUND_PENDING in ledger, got %v", repo.ledger)
	}
}
