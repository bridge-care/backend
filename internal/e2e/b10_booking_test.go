package e2e_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/ordersaga"
	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/services/booking"
	"github.com/bridge-care/backend/services/payment"
)

func TestB10StandaloneBooking(t *testing.T) {
	f := setupB10(t)
	t.Run("payment_unavailable", func(t *testing.T) { verifyB10Outage(t, f) })
	f.startPayment()
	t.Run("gateway_refund_releases_slot", func(t *testing.T) { verifyB10GatewayRefund(t, f) })
	t.Run("exclusion_constraint", func(t *testing.T) { verifyB10Exclusion(t, f) })
}

func verifyB10Outage(t *testing.T, f b10Fixture) {
	t.Helper()
	uri := f.apiURL + "/api/v1/bookings"
	req := b7BookingRequest()
	expectB7(t, http.MethodPost, uri, "", "", req, http.StatusUnauthorized)
	expectB7(t, http.MethodGet, f.apiURL+"/api/v1/admin/services", f.patient, "", nil, http.StatusForbidden)
	expectB7(t, http.MethodGet, f.apiURL+"/api/v1/admin/services", f.admin, "", nil, http.StatusOK)
	expectB7(t, http.MethodPost, uri, f.patient, uuid.NewString(), req, http.StatusServiceUnavailable)
	var cancelled int
	if err := f.mono.PGPool.QueryRow(t.Context(), `SELECT count(*) FROM home_care_bookings WHERE patient_id=$1 AND status='CANCELLED'`, f.patientID).Scan(&cancelled); err != nil || cancelled != 1 {
		t.Fatalf("expected one cancelled booking, got %d: %v", cancelled, err)
	}
}

func verifyB10GatewayRefund(t *testing.T, f b10Fixture) {
	t.Helper()
	req := b7BookingRequest()
	uri, key := f.apiURL+"/api/v1/bookings", uuid.NewString()
	first := dataB7[booking.CreateBookingResponse](t, expectB7(t, http.MethodPost, uri, f.patient, key, req, http.StatusCreated))
	replay := dataB7[booking.CreateBookingResponse](t, expectB7(t, http.MethodPost, uri, f.patient, key, req, http.StatusCreated))
	if first.BookingID != replay.BookingID || first.PaymentDetails != replay.PaymentDetails {
		t.Fatal("idempotent create changed booking or payment")
	}
	f.settle(t, first.PaymentDetails.OrderID, first.TotalPrice)
	f.waitOrder(t, ordersaga.Booking, first.BookingID, "CONFIRMED")
	expectB7(t, http.MethodPost, uri, f.other, uuid.NewString(), req, http.StatusConflict)
	f.gatewayRefund(t, first)
	f.waitOrder(t, ordersaga.Booking, first.BookingID, "REFUNDED")
	f.waitProjection(t, "BOOKING", first.BookingID, "REFUNDED")
	f.assertRefundReason(t, first.BookingID, "GATEWAY_REFUND")
	second := createB7Booking(t, f.b7Fixture, f.other, req)
	f.settle(t, second.PaymentDetails.OrderID, second.TotalPrice)
	f.waitOrder(t, ordersaga.Booking, second.BookingID, "CONFIRMED")
	f.verifyAdminRefund(t, second)
	f.verifyStartedBooking(t)
	if _, err := f.payment.Exec(t.Context(), `DELETE FROM payment_orders WHERE order_type='BOOKING' AND order_ref=$1`, first.BookingID); err != nil {
		t.Fatal(err)
	}
	if out, err := f.republish(t.Context()); err != nil {
		t.Fatalf("republish booking: %v: %s", err, out)
	}
	f.waitProjection(t, "BOOKING", first.BookingID, "REFUNDED")
}

func (f b10Fixture) verifyAdminRefund(t *testing.T, order booking.CreateBookingResponse) {
	t.Helper()
	expectB7(t, http.MethodPatch, f.apiURL+"/api/v1/bookings/"+order.BookingID.String()+"/status", f.other, "",
		booking.UpdateBookingStatusRequest{Status: "CANCELLED"}, http.StatusOK)
	f.waitOrder(t, ordersaga.Booking, order.BookingID, "REQUIRES_REFUND")
	f.waitProjection(t, "BOOKING", order.BookingID, "REQUIRES_REFUND")
	payload := payment.ProcessRefundRequest{OrderID: order.PaymentDetails.OrderID, Reason: "Patient cancelled paid booking"}
	key := uuid.NewString()
	for range 2 {
		expectB7(t, http.MethodPost, f.paymentURL+"/api/v1/admin/refunds", f.admin, key, payload, http.StatusOK)
	}
	f.waitOrder(t, ordersaga.Booking, order.BookingID, "REFUNDED")
	f.assertRefundReason(t, order.BookingID, "ORDER_CANCELLED")
}

func (f b10Fixture) verifyStartedBooking(t *testing.T) {
	t.Helper()
	order := createB7Booking(t, f.b7Fixture, f.patient, b7BookingRequest())
	f.settle(t, order.PaymentDetails.OrderID, order.TotalPrice)
	f.waitOrder(t, ordersaga.Booking, order.BookingID, "CONFIRMED")
	for _, status := range []string{"IN_TRANSIT", "IN_SERVICE"} {
		expectB7(t, http.MethodPatch, f.apiURL+"/api/v1/bookings/"+order.BookingID.String()+"/status", f.nurse, "", booking.UpdateBookingStatusRequest{Status: status}, http.StatusOK)
	}
	f.gatewayRefund(t, order)
	f.waitOrder(t, ordersaga.Booking, order.BookingID, "IN_SERVICE")
}

func (f b10Fixture) gatewayRefund(t *testing.T, order booking.CreateBookingResponse) {
	t.Helper()
	orderID := order.PaymentDetails.OrderID
	uri := f.paymentURL + "/api/v1/payments/webhooks/midtrans"
	for range 2 {
		expectB7(t, http.MethodPost, uri, "", "", f.webhook(orderID, order.TotalPrice, "refund"), http.StatusOK)
	}
	var balanced bool
	var eventID uuid.UUID
	if err := f.payment.QueryRow(t.Context(), `SELECT count(*) FILTER (WHERE entry_type='CREDIT')=1
	 AND count(*) FILTER (WHERE entry_type='DEBIT' AND reason_code='GATEWAY_REFUND')=1
	 AND sum(CASE WHEN entry_type='CREDIT' THEN amount ELSE -amount END)=0,
	 (SELECT id FROM outbox WHERE source='payment' AND name='refunded' AND aggregate_id=$1)
	 FROM financial_ledger_entries WHERE order_id=$1`, orderID).Scan(&balanced, &eventID); err != nil || !balanced {
		t.Fatalf("expected one full reversal: %v", err)
	}
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		var done bool
		err := f.mono.PGPool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM inbox WHERE consumer='booking_payment' AND event_id=$1)
		 AND NOT EXISTS (SELECT 1 FROM dead_events WHERE consumer='booking_payment' AND event_id=$1)`, eventID).Scan(&done)
		return done, err
	})
}

func (f b10Fixture) assertRefundReason(t *testing.T, id uuid.UUID, want string) {
	t.Helper()
	var reason string
	if err := f.mono.PGPool.QueryRow(t.Context(), `SELECT refund_reason FROM home_care_bookings WHERE id=$1`, id).Scan(&reason); err != nil || reason != want {
		t.Fatalf("refund reason %q, want %q: %v", reason, want, err)
	}
}
