package e2e_test

import (
	"context"
	"net/http"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/platform/ordersaga"
	"github.com/bridge-care/backend/internal/republish"
	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/services/payment"
)

func (f splitPaymentFixture) webhook(order string, amount decimal.Decimal, status string) payment.MidtransWebhookPayload {
	gross := amount.StringFixed(2)
	return payment.MidtransWebhookPayload{OrderID: order, StatusCode: "200", GrossAmount: gross, TransactionStatus: status,
		SignatureKey: signE2EWebhook(order, "200", gross, fixtureWebhookKey)}
}

func (f splitPaymentFixture) settle(t *testing.T, order string, amount decimal.Decimal) {
	t.Helper()
	expectResponse(t, http.MethodPost, f.paymentURL+"/api/v1/payments/webhooks/midtrans", "", "", f.webhook(order, amount, "settlement"), http.StatusOK)
}

func (f splitPaymentFixture) waitOrder(t *testing.T, store ordersaga.Store, ref uuid.UUID, want string) {
	t.Helper()
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		var order ordersaga.Order
		err := pgx.BeginFunc(ctx, f.mono.PGPool, func(tx pgx.Tx) error {
			var err error
			order, err = store.Read(ctx, tx, ref)
			return err
		})
		return order.Status == want, err
	})
}

func (f splitPaymentFixture) waitProjection(t *testing.T, kind string, ref uuid.UUID, want string) {
	t.Helper()
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		var ready bool
		err := f.payment.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM payment_orders WHERE order_type=$1 AND order_ref=$2 AND status=$3)`, kind, ref, want).Scan(&ready)
		return ready, err
	})
}

func (f splitPaymentFixture) refund(t *testing.T, order, kind string, store ordersaga.Store, ref uuid.UUID) {
	t.Helper()
	f.waitProjection(t, kind, ref, "REQUIRES_REFUND")
	admin := f.login(t, fixtureAdminEmail)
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

func TestSplitPaymentWebhookOrderingAndConcurrency(t *testing.T) {
	f := setupSplitPayment(t)
	f.startPayment()
	bearer := f.login(t, fixturePatientEmail)
	order := createServiceBooking(t, f, bearer, newBookingRequest())
	uri := f.paymentURL + "/api/v1/payments/webhooks/midtrans"
	payload := f.webhook(order.PaymentDetails.OrderID, order.TotalPrice, "settlement")
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			status, body, err := sendServiceRequest(t.Context(), http.MethodPost, uri, "", "", payload)
			if err != nil || status != http.StatusOK {
				t.Errorf("concurrent webhook: %d %s: %v", status, body, err)
			}
		})
	}
	wg.Wait()
	for _, status := range []string{"pending", "expire", "settlement"} {
		expectResponse(t, http.MethodPost, uri, "", "", f.webhook(order.PaymentDetails.OrderID, order.TotalPrice, status), http.StatusOK)
	}
	f.waitOrder(t, ordersaga.Booking, order.BookingID, "CONFIRMED")
	var settlementOnly bool
	if err := f.payment.QueryRow(t.Context(), `SELECT transaction_status='SETTLEMENT' AND
	 (SELECT count(*) FROM financial_ledger_entries WHERE order_id=$1 AND entry_type='CREDIT')=1 FROM payments WHERE order_id=$1`, order.PaymentDetails.OrderID).Scan(&settlementOnly); err != nil || !settlementOnly {
		t.Fatalf("webhook changed a settled payment or created multiple credits: %v", err)
	}
}

func TestRepublishRebuildsPaymentOrdersWithoutFinancialWrites(t *testing.T) {
	f := setupSplitPayment(t)
	f.startPayment()
	if _, err := f.mono.PGPool.Exec(t.Context(), `
	 INSERT INTO home_care_bookings (id,booking_code,patient_id,healthcare_provider_id,booking_period,service_address,service_latitude,service_longitude,base_price,total_price,status)
	 VALUES ('b7000000-0000-0000-0000-000000000001','REPLAY-ORDER','60000000-0000-0000-0000-000000000006','31000000-0000-0000-0000-000000000003',tstzrange(now(),now()+interval '1 hour','[)'),'Jakarta',-6.2,106.8,100000,100000,'CONFIRMED');
	 INSERT INTO consultations (id,consultation_code,patient_id,doctor_id,price,max_duration_seconds,status)
	 VALUES ('c7000000-0000-0000-0000-000000000001','REPLAY-ORDER','60000000-0000-0000-0000-000000000006','21000000-0000-0000-0000-000000000002',150000,1800,'REQUIRES_REFUND');
	 INSERT INTO ambulance_requests (id,request_code,patient_id,pickup_address,pickup_latitude,pickup_longitude,status,total_fare)
	 VALUES ('a7000000-0000-0000-0000-000000000001','REPLAY-ORDER','60000000-0000-0000-0000-000000000006','Jakarta',-6.2,106.8,'COMPLETED',180000);
	`); err != nil {
		t.Fatal(err)
	}
	var before int
	if err := f.payment.QueryRow(t.Context(), `SELECT count(*) FROM payment_orders`).Scan(&before); err != nil || before != 0 {
		t.Fatalf("expected empty payment projection, got %d: %v", before, err)
	}
	if err := republish.Run(t.Context(), f.mono.PGPool, "orders"); err != nil {
		t.Fatal(err)
	}
	f.waitProjection(t, "BOOKING", uuid.MustParse("b7000000-0000-0000-0000-000000000001"), "CONFIRMED")
	f.waitProjection(t, "CONSULTATION", uuid.MustParse("c7000000-0000-0000-0000-000000000001"), "REQUIRES_REFUND")
	f.waitProjection(t, "AMBULANCE", uuid.MustParse("a7000000-0000-0000-0000-000000000001"), "COMPLETED")
	var unchanged bool
	if err := f.payment.QueryRow(t.Context(), `SELECT NOT EXISTS (SELECT 1 FROM payments) AND NOT EXISTS (SELECT 1 FROM financial_ledger_entries) AND NOT EXISTS (SELECT 1 FROM outbox WHERE source='payment')`).Scan(&unchanged); err != nil || !unchanged {
		t.Fatalf("order replay wrote financial data: %v", err)
	}
}
