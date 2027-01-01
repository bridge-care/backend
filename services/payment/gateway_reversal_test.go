package payment_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/internal/testutil/sagatest"
	"github.com/bridge-care/backend/services/payment"
)

func TestGatewayReversals(t *testing.T) {
	for _, tc := range []struct {
		name, mode, terminal, debitReason string
		beforeSettlement, capture         bool
	}{
		{"refund then duplicate and rejected admin", "refund", "REFUND", "GATEWAY_REFUND", false, false},
		{"admin then webhook", "admin-first", "REFUND", "MANUAL_ADMIN_REFUND", false, false},
		{"admin and webhook concurrently", "concurrent", "REFUND", "", false, false},
		{"chargeback after capture", "chargeback", "CHARGEBACK", "GATEWAY_CHARGEBACK", false, true},
		{"partial then full refund", "partial", "REFUND", "GATEWAY_REFUND", false, false},
		{"refund without settlement", "refund", "REFUND", "", true, false},
		{"chargeback without settlement", "chargeback", "CHARGEBACK", "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			env := testutil.SetupTestEnv(t)
			sagatest.StartRelay(t, env)
			amount := decimal.NewFromInt(200000)
			id, order := seedPendingBookingPayment(ctx, t, env, 10, amount, "EXPIRED")
			const key = "reversal-test-key"
			svc := payment.NewService(payment.NewRepository(env.PGPool), &config.Config{MidtransServerKey: key}, env.RedisClient)
			handler := payment.NewHandler(svc)
			webhook := func(status string, refundAmount any) *httptest.ResponseRecorder {
				payload := map[string]any{"order_id": order, "status_code": "200", "gross_amount": amount.StringFixed(2), "transaction_status": status,
					"signature_key": signMidtransTest(order, "200", amount.StringFixed(2), key)}
				if refundAmount != nil {
					payload["refund_amount"] = refundAmount
				}
				raw, _ := json.Marshal(payload)
				rec := httptest.NewRecorder()
				handler.HandleMidtransWebhook(rec, httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/payments/webhooks/midtrans", bytes.NewReader(raw)))
				return rec
			}
			send := func(status string, refundAmount any) {
				t.Helper()
				if rec := webhook(status, refundAmount); rec.Code != http.StatusOK {
					t.Fatalf("webhook %s: %d %s", status, rec.Code, rec.Body)
				}
			}
			if !tc.beforeSettlement {
				send("settlement", nil)
				sagatest.WaitStatus(t, env, "BOOKING", id, "REQUIRES_REFUND")
			}
			if tc.capture {
				if _, err := env.PGPool.Exec(ctx, `UPDATE payments SET transaction_status='CAPTURE' WHERE order_id=$1`, order); err != nil {
					t.Fatal(err)
				}
			}
			admin := func() error {
				_, err := svc.ProcessRefund(ctx, audit.Actor{Role: "ADMIN"}, &payment.ProcessRefundRequest{OrderID: order, Reason: "manual reversal"})
				return err
			}
			switch tc.mode {
			case "admin-first":
				if err := admin(); err != nil {
					t.Fatal(err)
				}
				send("refund", nil)
			case "concurrent":
				ready, started := make(chan error, 1), make(chan struct{})
				go func() { <-started; ready <- admin() }()
				close(started)
				rec := webhook("refund", nil)
				if err := <-ready; err != nil && !errors.Is(err, payment.ErrRefundNotEligible) {
					t.Fatal(err)
				}
				if rec.Code != http.StatusOK {
					t.Fatalf("refund: %d %s", rec.Code, rec.Body)
				}
			case "partial":
				send("partial_refund", nil)
				send("refund", "50000.00")
				var unchanged bool
				if err := env.PGPool.QueryRow(ctx, `SELECT transaction_status='SETTLEMENT' AND NOT EXISTS (SELECT 1 FROM financial_ledger_entries WHERE order_id=$1 AND entry_type='DEBIT') FROM payments WHERE order_id=$1`, order).Scan(&unchanged); err != nil || !unchanged {
					t.Fatalf("partial refund changed settled payment or ledger: %v", err)
				}
				send("refund", 200000)
			default:
				send(tc.mode, nil)
				send(tc.mode, nil)
				if !tc.beforeSettlement && tc.mode == "refund" {
					if err := admin(); !errors.Is(err, payment.ErrRefundNotEligible) {
						t.Fatalf("admin after webhook: %v", err)
					}
				}
			}
			want, events := 1, 0
			if tc.beforeSettlement {
				want = 0
			}
			if want == 1 && tc.terminal == "REFUND" {
				events = 1
			}
			var credit, debit, refunded, audits int
			var net, lastBalance decimal.Decimal
			var reason, status, role string
			err := env.PGPool.QueryRow(ctx, `SELECT
     count(*) FILTER(WHERE entry_type='CREDIT'),count(*) FILTER(WHERE entry_type='DEBIT'),
     COALESCE(sum(CASE WHEN entry_type='CREDIT' THEN amount ELSE -amount END),0),
     COALESCE(max(reason_code) FILTER(WHERE entry_type='DEBIT'),''),
     (SELECT count(*) FROM outbox WHERE source='payment' AND name='refunded' AND aggregate_id=$1),
     (SELECT count(*) FROM outbox WHERE source='payment' AND name='audit_recorded' AND payload->>'entity_id'=$1 AND payload->>'action'<>'PAYMENT_SETTLED'),
     COALESCE((SELECT max(payload->>'user_role') FROM outbox WHERE source='payment' AND name='audit_recorded' AND payload->>'entity_id'=$1 AND payload->>'action'<>'PAYMENT_SETTLED'),''),
     COALESCE((SELECT balance_after FROM financial_ledger_entries WHERE order_id=$1 ORDER BY created_at DESC LIMIT 1),0),
     (SELECT transaction_status::text FROM payments WHERE order_id=$1)
     FROM financial_ledger_entries WHERE order_id=$1`, order).Scan(&credit, &debit, &net, &reason, &refunded, &audits, &role, &lastBalance, &status)
			wantRole := ""
			if want == 1 {
				wantRole = "SYSTEM"
				if reason == "MANUAL_ADMIN_REFUND" {
					wantRole = "ADMIN"
				}
			}
			if err != nil || role != wantRole || !lastBalance.IsZero() || credit != want || debit != want || !net.IsZero() || refunded != events || audits != want || status != tc.terminal || tc.debitReason != "" && reason != tc.debitReason {
				t.Fatalf("status=%s credit=%d debit=%d net=%s refunded=%d audit=%d role=%s balance=%s reason=%s: %v", status, credit, debit, net, refunded, audits, role, lastBalance, reason, err)
			}
			if events == 1 {
				testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
					var refunded bool
					err := env.PGPool.QueryRow(ctx, `SELECT status='REFUNDED' FROM home_care_bookings WHERE id=$1`, id).Scan(&refunded)
					return refunded, err
				})
			}
		})
	}
}
