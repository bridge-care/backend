package e2e_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/ordersaga"
	"github.com/bridge-care/backend/services/consultation"
)

func TestSplitPaymentConsultationCancelsDuringOutageThenRefundsWaitingRoom(t *testing.T) {
	f := setupSplitPayment(t)
	bearer := f.login(t, fixturePatientEmail)
	doctor := uuid.MustParse("21000000-0000-0000-0000-000000000002")
	start := tomorrowJakartaHour(11)
	if _, err := f.mono.PGPool.Exec(t.Context(), `INSERT INTO doctor_schedules (doctor_id,day_of_week,start_time,end_time,max_quota,is_active)
	 VALUES ($1,$2,'00:00','23:59',5,true) ON CONFLICT (doctor_id,day_of_week,start_time) DO NOTHING`, doctor, int(start.Add(7*time.Hour).Weekday())); err != nil {
		t.Fatal(err)
	}
	req := consultation.CreateConsultationRequest{DoctorID: doctor, ScheduledStart: &start}
	expectResponse(t, http.MethodPost, f.apiURL+"/api/v1/consultations", bearer, "", req, http.StatusServiceUnavailable)
	var cancelled int
	if err := f.mono.PGPool.QueryRow(t.Context(), `SELECT count(*) FROM consultations WHERE patient_id=$1 AND status='CANCELLED'`, sagaPatient).Scan(&cancelled); err != nil || cancelled != 1 {
		t.Fatalf("expected cancelled consultation after payment outage: %d: %v", cancelled, err)
	}
	f.startPayment()
	data := expectResponse(t, http.MethodPost, f.apiURL+"/api/v1/consultations", bearer, "", req, http.StatusCreated)
	order := decodeResponseData[consultation.CreateConsultationResponse](t, data)
	f.settle(t, order.PaymentDetails.OrderID, order.Price)
	f.waitOrder(t, ordersaga.Consultation, order.ConsultationID, "PAID_WAITING_DOCTOR")
	if _, err := f.mono.PGPool.Exec(t.Context(), `UPDATE consultations SET scheduled_start=now()-interval '12 minutes',paid_at=now()-interval '11 minutes' WHERE id=$1`, order.ConsultationID); err != nil {
		t.Fatal(err)
	}
	if err := consultation.NewRepository(f.mono.PGPool).ReconcileWaitingRoom(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.refund(t, order.PaymentDetails.OrderID, "CONSULTATION", ordersaga.Consultation, order.ConsultationID)
}
