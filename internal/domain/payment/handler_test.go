package payment

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/platform/middleware"
)

type mockPaymentService struct{}

func (m *mockPaymentService) ProcessWebhook(ctx context.Context, payload *MidtransWebhookPayload) (*WebhookProcessingResult, error) {
	return &WebhookProcessingResult{
		OrderID: payload.OrderID,
		Action:  "MUTATION_APPLIED",
		Status:  "CONFIRMED",
	}, nil
}

func (m *mockPaymentService) CreateSnapTransaction(ctx context.Context, req *CreateSnapTokenRequest) (*CreateSnapTokenResponse, error) {
	return &CreateSnapTokenResponse{
		OrderID:     req.OrderID,
		Token:       "snap-token-123",
		RedirectURL: "https://midtrans.com/pay",
	}, nil
}

func (m *mockPaymentService) GetPayment(ctx context.Context, orderID string) (*Payment, error) {
	return &Payment{
		ID:                uuid.New(),
		OrderID:           orderID,
		GrossAmount:       decimal.NewFromInt(150000),
		TransactionStatus: "SETTLEMENT",
	}, nil
}

func TestPaymentHandler(t *testing.T) {
	svc := &mockPaymentService{}
	h := NewHandler(svc)

	webhookBody, _ := json.Marshal(MidtransWebhookPayload{
		OrderID:           "ORDER-01",
		StatusCode:        "200",
		GrossAmount:       "150000.00",
		TransactionStatus: "settlement",
		SignatureKey:      "dummy",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/payments/midtrans-webhook", bytes.NewReader(webhookBody))
	rec := httptest.NewRecorder()
	h.HandleMidtransWebhook(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	snapBody, _ := json.Marshal(CreateSnapTokenRequest{
		OrderID:     "ORDER-02",
		GrossAmount: decimal.NewFromInt(200000),
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/payments/snap-token", bytes.NewReader(snapBody))
	claims := &middleware.UserClaims{UserID: uuid.New().String(), Role: "PATIENT"}
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserContextKey, claims))
	rec = httptest.NewRecorder()
	h.CreateSnapToken(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
}
