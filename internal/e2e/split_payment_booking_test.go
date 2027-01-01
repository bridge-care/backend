package e2e_test

import (
	"bytes"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/bridge-care/backend/internal/platform/ordersaga"
	"github.com/bridge-care/backend/services/booking"
)

func newBookingRequest() booking.CreateBookingRequest {
	start := tomorrowJakartaHour(10)
	return booking.CreateBookingRequest{HealthcareProviderID: sagaProvider, StartTime: start, EndTime: start.Add(time.Hour), ServiceAddress: "Jakarta", ServiceLatitude: -6.2, ServiceLongitude: 106.8}
}

func createServiceBooking(t *testing.T, f splitPaymentFixture, bearer string, req booking.CreateBookingRequest) booking.CreateBookingResponse {
	t.Helper()
	data := expectResponse(t, http.MethodPost, f.apiURL+"/api/v1/bookings", bearer, "", req, http.StatusCreated)
	order := decodeResponseData[booking.CreateBookingResponse](t, data)
	if order.PaymentDetails.SnapToken == "" {
		t.Fatal("booking has no Snap token")
	}
	return order
}

func TestSplitPaymentBookingCancelsDuringOutageThenSettlesAndRefunds(t *testing.T) {
	f := setupSplitPayment(t)
	bearer := f.login(t, fixturePatientEmail)
	req := newBookingRequest()
	data := expectResponse(t, http.MethodPost, f.apiURL+"/api/v1/bookings", bearer, "", req, http.StatusServiceUnavailable)
	if !bytes.Contains(data, []byte("Payment gateway is temporarily unavailable")) {
		t.Fatalf("checkout response changed: %s", data)
	}
	var cancelled int
	if err := f.mono.PGPool.QueryRow(t.Context(), `SELECT count(*) FROM home_care_bookings WHERE patient_id=$1 AND status='CANCELLED'`, sagaPatient).Scan(&cancelled); err != nil || cancelled != 1 {
		t.Fatalf("expected cancelled order after unavailable payment: %d: %v", cancelled, err)
	}
	key := fmt.Sprintf("lock:slot:%s:%d", req.HealthcareProviderID, req.StartTime.Unix())
	if count, err := f.mono.RedisClient.Exists(t.Context(), key).Result(); err != nil || count != 0 {
		t.Fatalf("cancelled booking still owns the slot: %d: %v", count, err)
	}
	f.startPayment()
	order := createServiceBooking(t, f, bearer, req)
	f.settle(t, order.PaymentDetails.OrderID, order.TotalPrice)
	f.waitOrder(t, ordersaga.Booking, order.BookingID, "CONFIRMED")
	expectResponse(t, http.MethodPatch, f.apiURL+"/api/v1/bookings/"+order.BookingID.String()+"/status", bearer, "", booking.UpdateBookingStatusRequest{Status: "CANCELLED"}, http.StatusOK)
	f.refund(t, order.PaymentDetails.OrderID, "BOOKING", ordersaga.Booking, order.BookingID)
	var empty bool
	if err := f.mono.PGPool.QueryRow(t.Context(), `SELECT NOT EXISTS(SELECT 1 FROM payments) AND NOT EXISTS(SELECT 1 FROM financial_ledger_entries)`).Scan(&empty); err != nil || !empty {
		t.Fatalf("API wrote to local payment tables in split mode: %v", err)
	}
}
