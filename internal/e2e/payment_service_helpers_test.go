package e2e_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/platform/ordersaga"
	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/services/payment"
)

func (f orderServiceFixture) webhook(order string, amount decimal.Decimal, status string) payment.MidtransWebhookPayload {
	gross := amount.StringFixed(2)
	return payment.MidtransWebhookPayload{OrderID: order, StatusCode: "200", GrossAmount: gross, TransactionStatus: status,
		SignatureKey: signE2EWebhook(order, "200", gross, fixtureWebhookKey)}
}

func (f orderServiceFixture) settle(t *testing.T, order string, amount decimal.Decimal) {
	t.Helper()
	expectResponse(t, http.MethodPost, f.paymentURL+"/api/v1/payments/webhooks/midtrans", "", "", f.webhook(order, amount, "settlement"), http.StatusOK)
}

func (f orderServiceFixture) waitOrder(t *testing.T, store ordersaga.Store, ref uuid.UUID, want string) {
	t.Helper()
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		var order ordersaga.Order
		err := pgx.BeginFunc(ctx, f.owner.PGPool, func(tx pgx.Tx) error {
			var err error
			order, err = store.Read(ctx, tx, ref)
			return err
		})
		return order.Status == want, err
	})
}

func (f orderServiceFixture) waitProjection(t *testing.T, kind string, ref uuid.UUID, want string) {
	t.Helper()
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		var ready bool
		err := f.payment.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM payment_orders WHERE order_type=$1 AND order_ref=$2 AND status=$3)`, kind, ref, want).Scan(&ready)
		return ready, err
	})
}

func (f orderServiceFixture) refund(t *testing.T, admin, order, kind string, store ordersaga.Store, ref uuid.UUID) {
	t.Helper()
	f.waitProjection(t, kind, ref, "REQUIRES_REFUND")
	payload := payment.ProcessRefundRequest{OrderID: order, Reason: "Refund after order changes"}
	key := uuid.NewString()
	for range 2 {
		expectResponse(t, http.MethodPost, f.paymentURL+"/api/v1/admin/refunds", admin, key, payload, http.StatusOK)
	}
	f.waitOrder(t, store, ref, "REFUNDED")
	f.waitProjection(t, kind, ref, "REFUNDED")
	var balanced bool
	if err := f.payment.QueryRow(t.Context(), `SELECT count(*) FILTER (WHERE entry_type='CREDIT')=1
	 AND count(*) FILTER (WHERE entry_type='DEBIT')=1 AND sum(CASE WHEN entry_type='CREDIT' THEN amount ELSE -amount END)=0
	 FROM financial_ledger_entries WHERE order_id=$1`, order).Scan(&balanced); err != nil || !balanced {
		t.Fatalf("credit and debit for %s do not match: %v", order, err)
	}
	expectResponse(t, http.MethodGet, f.paymentURL+"/api/v1/admin/ledger-entries", admin, "", nil, http.StatusOK)
}
