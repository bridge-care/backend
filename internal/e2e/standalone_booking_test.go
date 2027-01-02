package e2e_test

import (
	"bytes"
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/services/booking"
	"github.com/bridge-care/backend/services/payment"
)

func (f standaloneFixture) verifyBooking(t *testing.T) {
	uri := f.urls["booking"] + "/api/v1/bookings"
	request := newBookingRequest()
	key := uuid.NewString()
	data := expectResponse(t, http.MethodPost, uri, f.patient.AccessToken, key, request, http.StatusCreated)
	order := decodeResponseData[booking.CreateBookingResponse](t, data)
	if order.Status != "PENDING_PAYMENT" || order.PaymentDetails.SnapToken == "" {
		t.Fatalf("booking lacks pending payment: %+v", order)
	}
	f.settleOrder(t, order.PaymentDetails.OrderID, order.TotalPrice)
	f.waitProjection(t, "booking", `SELECT EXISTS (SELECT 1 FROM home_care_bookings WHERE id=$1 AND patient_id=$2 AND status='CONFIRMED')`, order.BookingID, f.patient.User.ID)
	f.waitProjection(t, "reporting", `SELECT EXISTS (SELECT 1 FROM reporting_orders WHERE order_ref=$1 AND order_type='BOOKING' AND status='CONFIRMED')`, order.BookingID)
	f.checkPaymentOrder(t, order.PaymentDetails.OrderID, order.BookingID, "SETTLEMENT")
	f.checkNotifications(t, order.BookingID, "CONFIRMED")
	f.waitForAudit(t, "BOOKING_CREATED", order.BookingID.String())
	audit := expectResponse(t, http.MethodGet, f.urls["reporting"]+"/api/v1/admin/audit-logs?action=BOOKING_CREATED", f.admin.AccessToken, "", nil, http.StatusOK)
	if !bytes.Contains(audit, []byte(order.BookingID.String())) {
		t.Fatalf("reporting API omitted audit for booking %s", order.BookingID)
	}
	cancelled := decodeResponseData[booking.BookingStatusMutationResponse](t, expectResponse(t, http.MethodPatch, uri+"/"+order.BookingID.String()+"/status", f.patient.AccessToken, "", booking.UpdateBookingStatusRequest{Status: "CANCELLED"}, http.StatusOK))
	if cancelled.BookingID != order.BookingID || cancelled.CurrentStatus != "REQUIRES_REFUND" {
		t.Fatalf("cancellation did not preserve booking identity: %+v", cancelled)
	}
	f.refundBooking(t, order)
}

func (f standaloneFixture) refundBooking(t *testing.T, order booking.CreateBookingResponse) {
	t.Helper()
	orderID := order.PaymentDetails.OrderID
	f.waitProjection(t, "payment", `SELECT EXISTS (SELECT 1 FROM payment_orders WHERE order_ref=$1 AND patient_id=$2 AND status='REQUIRES_REFUND')`, order.BookingID, f.patient.User.ID)
	refund := payment.ProcessRefundRequest{OrderID: orderID, Reason: "Cancellation from booking"}
	key := uuid.NewString()
	for range 2 {
		expectResponse(t, http.MethodPost, f.urls["payment"]+"/api/v1/admin/refunds", f.admin.AccessToken, key, refund, http.StatusOK)
	}
	f.waitProjection(t, "booking", `SELECT EXISTS (SELECT 1 FROM home_care_bookings WHERE id=$1 AND status='REFUNDED')`, order.BookingID)
	f.waitProjection(t, "reporting", `SELECT EXISTS (SELECT 1 FROM reporting_orders WHERE order_ref=$1 AND order_type='BOOKING' AND status='REFUNDED')`, order.BookingID)
	f.waitProjection(t, "payment", `SELECT count(*) FILTER (WHERE entry_type='CREDIT')=1 AND count(*) FILTER (WHERE entry_type='DEBIT')=1 AND sum(CASE WHEN entry_type='CREDIT' THEN amount ELSE -amount END)=0 FROM financial_ledger_entries WHERE order_id=$1`, orderID)
	f.checkPaymentOrder(t, orderID, order.BookingID, "REFUND")
	f.checkNotifications(t, order.BookingID, "refunded")
	metrics := expectResponse(t, http.MethodGet, f.urls["reporting"]+"/api/v1/admin/metrics", f.admin.AccessToken, "", nil, http.StatusOK)
	if !bytes.Contains(metrics, []byte(`"ledger_balance"`)) || !bytes.Contains(metrics, []byte(`"active_bookings"`)) {
		t.Fatalf("metrics are incomplete: %s", metrics)
	}
}

func (f standaloneFixture) verifyCancellationDuringBilling(t *testing.T) {
	const hold = `CREATE FUNCTION hold_payment_claim() RETURNS trigger LANGUAGE plpgsql AS $$
	BEGIN
		NEW.snap_claim_id := uuid_generate_v4();
		NEW.snap_claim_until := CURRENT_TIMESTAMP + interval '1 minute';
		RETURN NEW;
	END;
	$$;
	CREATE TRIGGER hold_payment_claim BEFORE INSERT ON payments FOR EACH ROW WHEN (NEW.booking_id IS NOT NULL) EXECUTE FUNCTION hold_payment_claim();`
	pool := f.dbs["payment"]
	if _, err := pool.Exec(t.Context(), hold); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), `DROP TRIGGER hold_payment_claim ON payments; DROP FUNCTION hold_payment_claim()`); err != nil {
			t.Error(err)
		}
	})
	uri := f.urls["booking"] + "/api/v1/bookings"
	request := newBookingRequest()
	request.StartTime = request.StartTime.Add(2 * time.Hour)
	request.EndTime = request.EndTime.Add(2 * time.Hour)
	type createResult struct {
		status int
		body   []byte
		err    error
	}
	result := make(chan createResult, 1)
	go func() {
		status, body, err := sendServiceRequest(t.Context(), http.MethodPost, uri, f.patient.AccessToken, uuid.NewString(), request)
		result <- createResult{status, body, err}
	}()
	var id uuid.UUID
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		var pending *string
		err := pool.QueryRow(ctx, `SELECT (SELECT booking_id::text FROM payments WHERE patient_id=$1 AND snap_claim_id IS NOT NULL AND payment_token IS NULL LIMIT 1)`, f.patient.User.ID).Scan(&pending)
		if err != nil || pending == nil {
			return false, err
		}
		id, err = uuid.Parse(*pending)
		return err == nil, err
	})
	select {
	case early := <-result:
		t.Fatalf("billing was not still running: %+v", early)
	default:
	}
	expectResponse(t, http.MethodPatch, uri+"/"+id.String()+"/status", f.patient.AccessToken, "", booking.UpdateBookingStatusRequest{Status: "CANCELLED"}, http.StatusOK)
	got := <-result
	if got.err != nil || got.status != http.StatusServiceUnavailable || bytes.Contains(got.body, []byte("snap_token")) {
		t.Fatalf("cancelled booking returned a payment token: %d %s %v", got.status, got.body, got.err)
	}
	f.waitProjection(t, "payment", `SELECT EXISTS (SELECT 1 FROM payments WHERE booking_id=$1 AND transaction_status='CANCEL' AND payment_token IS NULL)`, id)
	f.waitProjection(t, "booking", `SELECT EXISTS (SELECT 1 FROM home_care_bookings WHERE id=$1 AND status='CANCELLED')`, id)
}

func (f standaloneFixture) settleOrder(t *testing.T, id string, amount decimal.Decimal) {
	t.Helper()
	splitPaymentFixture{paymentURL: f.urls["payment"]}.settle(t, id, amount)
}

func (f standaloneFixture) checkPaymentOrder(t *testing.T, id string, bookingID uuid.UUID, status string) {
	t.Helper()
	data := decodeResponseData[payment.Payment](t, expectResponse(t, http.MethodGet, f.urls["payment"]+"/api/v1/payments/"+id, f.patient.AccessToken, "", nil, http.StatusOK))
	if data.OrderID != id || data.BookingID == nil || *data.BookingID != bookingID || data.TransactionStatus != status {
		t.Fatalf("payment API disagrees with booking: %+v", data)
	}
}

func (f standaloneFixture) checkNotifications(t *testing.T, ref uuid.UUID, event string) {
	t.Helper()
	f.waitProjection(t, "notification", `SELECT count(*)=2 FROM notification_deliveries d JOIN notification_orders o USING(order_type,order_ref) WHERE o.order_ref=$1 AND o.patient_id=$2 AND d.event_name=$3 AND d.status='SKIPPED' AND d.attempts>0`, ref, f.patient.User.ID, event)
}

func (f standaloneFixture) waitProjection(t *testing.T, service, query string, args ...any) {
	t.Helper()
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		var ready bool
		err := f.dbs[service].QueryRow(ctx, query, args...).Scan(&ready)
		return ready, err
	})
}
