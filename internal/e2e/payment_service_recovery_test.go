package e2e_test

import (
	"bytes"
	"fmt"
	"net/http"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/ordersaga"
	"github.com/bridge-care/backend/services/booking"
	"github.com/bridge-care/backend/services/consultation"
)

func TestPaymentServiceOrderRecovery(t *testing.T) {
	f := setupStandaloneServices(t, "identity", "booking", "consultation", "ambulance", "payment")
	stopPayment := f.startPayment()
	if !t.Run("republish_order_projections", f.verifyOrderReplay) {
		return
	}
	stopPayment()

	bookingRequest := newBookingRequest()
	start := tomorrowJakartaHour(11)
	consultationRequest := consultation.CreateConsultationRequest{DoctorID: *f.doctor.User.ProviderID, ScheduledStart: &start}
	f.cancelBookingDuringOutage(t, bookingRequest)
	f.cancelConsultationDuringOutage(t, consultationRequest)
	f.startPayment()
	t.Run("settle_and_refund_booking", func(t *testing.T) { f.verifyBookingRecovery(t, bookingRequest) })
	t.Run("refund_expired_waiting_room", func(t *testing.T) { f.verifyConsultationRecovery(t, consultationRequest) })
}

func (f standaloneFixture) cancelBookingDuringOutage(t *testing.T, req booking.CreateBookingRequest) {
	t.Helper()
	f.waitProjection(t, "booking", `SELECT EXISTS (SELECT 1 FROM booking_providers WHERE id=$1 AND is_verified) AND EXISTS (SELECT 1 FROM booking_users WHERE id=$2 AND is_active)`, req.HealthcareProviderID, f.patient.User.ID)
	data := expectResponse(t, http.MethodPost, f.urls["booking"]+"/api/v1/bookings", f.patient.AccessToken, uuid.NewString(), req, http.StatusServiceUnavailable)
	if !bytes.Contains(data, []byte("Payment gateway is temporarily unavailable")) {
		t.Fatalf("checkout response changed: %s", data)
	}
	var cancelled int
	if err := f.dbs["booking"].QueryRow(t.Context(), `SELECT count(*) FROM home_care_bookings WHERE patient_id=$1 AND status='CANCELLED'`, f.patient.User.ID).Scan(&cancelled); err != nil || cancelled != 1 {
		t.Fatalf("expected one cancelled booking after payment outage: %d: %v", cancelled, err)
	}
	key := fmt.Sprintf("lock:slot:%s:%d", req.HealthcareProviderID, req.StartTime.Unix())
	if count, err := f.redis.Exists(t.Context(), key).Result(); err != nil || count != 0 {
		t.Fatalf("cancelled booking still owns the slot: %d: %v", count, err)
	}
}

func (f standaloneFixture) cancelConsultationDuringOutage(t *testing.T, req consultation.CreateConsultationRequest) {
	t.Helper()
	f.waitProjection(t, "consultation", `SELECT EXISTS (SELECT 1 FROM consultation_providers WHERE id=$1 AND is_verified) AND EXISTS (SELECT 1 FROM consultation_users WHERE id=$2 AND is_active)`, req.DoctorID, f.patient.User.ID)
	day := int(req.ScheduledStart.Weekday())
	schedule := consultation.UpsertDoctorSchedulesRequest{Schedules: []consultation.UpsertScheduleItem{{DayOfWeek: day, StartTime: "00:00", EndTime: "23:59", MaxQuota: 5, IsActive: true}}}
	expectResponse(t, http.MethodPut, f.urls["consultation"]+"/api/v1/doctors/me/schedules", f.doctor.AccessToken, "", schedule, http.StatusOK)
	expectResponse(t, http.MethodPost, f.urls["consultation"]+"/api/v1/consultations", f.patient.AccessToken, uuid.NewString(), req, http.StatusServiceUnavailable)
	var cancelled int
	if err := f.dbs["consultation"].QueryRow(t.Context(), `SELECT count(*) FROM consultations WHERE patient_id=$1 AND status='CANCELLED'`, f.patient.User.ID).Scan(&cancelled); err != nil || cancelled != 1 {
		t.Fatalf("expected one cancelled consultation after payment outage: %d: %v", cancelled, err)
	}
}

func (f standaloneFixture) verifyBookingRecovery(t *testing.T, req booking.CreateBookingRequest) {
	t.Helper()
	owner := f.orderService("booking")
	order := createServiceBooking(t, owner, f.patient.AccessToken, req)
	owner.verifyWebhookOrdering(t, order)
	owner.waitOrder(t, ordersaga.Booking, order.BookingID, "CONFIRMED")
	expectResponse(t, http.MethodPatch, owner.apiURL+"/api/v1/bookings/"+order.BookingID.String()+"/status", f.patient.AccessToken, "", booking.UpdateBookingStatusRequest{Status: "CANCELLED"}, http.StatusOK)
	owner.refund(t, f.admin.AccessToken, order.PaymentDetails.OrderID, ordersaga.BookingType, ordersaga.Booking, order.BookingID)
	var noFinancialTables bool
	if err := f.dbs["booking"].QueryRow(t.Context(), `SELECT to_regclass('payments') IS NULL AND to_regclass('financial_ledger_entries') IS NULL`).Scan(&noFinancialTables); err != nil || !noFinancialTables {
		t.Fatalf("booking owns payment tables: %v", err)
	}
}

func (f standaloneFixture) verifyConsultationRecovery(t *testing.T, req consultation.CreateConsultationRequest) {
	t.Helper()
	owner := f.orderService("consultation")
	data := expectResponse(t, http.MethodPost, owner.apiURL+"/api/v1/consultations", f.patient.AccessToken, uuid.NewString(), req, http.StatusCreated)
	order := decodeResponseData[consultation.CreateConsultationResponse](t, data)
	owner.settle(t, order.PaymentDetails.OrderID, order.Price)
	owner.waitOrder(t, ordersaga.Consultation, order.ConsultationID, "PAID_WAITING_DOCTOR")
	db := f.dbs["consultation"]
	if _, err := db.Exec(t.Context(), `UPDATE consultations SET scheduled_start=now()-interval '12 minutes',paid_at=now()-interval '11 minutes' WHERE id=$1`, order.ConsultationID); err != nil {
		t.Fatal(err)
	}
	if err := consultation.NewRepository(db).ReconcileWaitingRoom(t.Context()); err != nil {
		t.Fatal(err)
	}
	owner.refund(t, f.admin.AccessToken, order.PaymentDetails.OrderID, ordersaga.ConsultationType, ordersaga.Consultation, order.ConsultationID)
}

func (owner orderServiceFixture) verifyWebhookOrdering(t *testing.T, order booking.CreateBookingResponse) {
	t.Helper()
	orderID := order.PaymentDetails.OrderID
	uri := owner.paymentURL + "/api/v1/payments/webhooks/midtrans"
	payload := owner.webhook(orderID, order.TotalPrice, "settlement")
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
		expectResponse(t, http.MethodPost, uri, "", "", owner.webhook(orderID, order.TotalPrice, status), http.StatusOK)
	}
	var settlementOnly bool
	if err := owner.payment.QueryRow(t.Context(), `SELECT transaction_status='SETTLEMENT' AND
	 (SELECT count(*) FROM financial_ledger_entries WHERE order_id=$1 AND entry_type='CREDIT')=1 FROM payments WHERE order_id=$1`, orderID).Scan(&settlementOnly); err != nil || !settlementOnly {
		t.Fatalf("webhook changed a settled payment or created multiple credits: %v", err)
	}
}
