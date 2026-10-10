package payment

import (
	"context"
	"crypto/sha512"
	"encoding/hex"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/config"
)

type mockPaymentRepo struct {
	payments  map[string]*Payment
	webhooks  map[string]bool
	ledger    []string
	confirmed bool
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

func (m *mockPaymentRepo) RecordLedgerEntry(ctx context.Context, paymentID *uuid.UUID, orderID string, entryType string, amount float64, balanceAfter float64, reasonCode string, desc string) error {
	m.ledger = append(m.ledger, reasonCode)
	return nil
}

func (m *mockPaymentRepo) ConfirmTargetEntity(ctx context.Context, p *Payment) error {
	m.confirmed = true
	return nil
}

func TestVerifySignature(t *testing.T) {
	cfg := &config.Config{MidtransServerKey: "test-server-key"}
	repo := &mockPaymentRepo{
		payments: make(map[string]*Payment),
		webhooks: make(map[string]bool),
	}
	svc := NewService(repo, cfg)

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
	svc := NewService(repo, cfg)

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
