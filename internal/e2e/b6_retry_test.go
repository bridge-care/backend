package e2e_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	paymentcontract "github.com/bridge-care/backend/internal/contracts/payment"
	"github.com/bridge-care/backend/internal/domain/booking"
	"github.com/bridge-care/backend/internal/domain/consultation"
)

type failOnceForOrder struct{ failNext bool }

func (g *failOnceForOrder) CreateTransaction(ctx context.Context, req *paymentcontract.CreateSnapTokenRequest) (*paymentcontract.CreateSnapTokenResponse, error) {
	if g.failNext {
		g.failNext = false
		return unavailableSnap{}.CreateTransaction(ctx, req)
	}
	return (&stubE2ESnapGateway{}).CreateTransaction(ctx, req)
}

func TestCheckoutRetriesAfterGatewayFailureWithSameKey(t *testing.T) {
	gateway := &failOnceForOrder{}
	s := setupE2EOrders(t, gateway)
	patient := s.loginSeededPatient(t)
	start := tomorrowJakartaHour(13)
	doctor := uuid.MustParse("21000000-0000-0000-0000-000000000002")
	if _, err := s.env.PGPool.Exec(t.Context(), `INSERT INTO doctor_schedules (doctor_id,day_of_week,start_time,end_time,max_quota,is_active)
 VALUES ($1,$2,'00:00','23:59',5,true) ON CONFLICT (doctor_id,day_of_week,start_time) DO UPDATE SET is_active=true`, doctor, int(start.In(time.FixedZone("Asia/Jakarta", 7*3600)).Weekday())); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path, counts string
		body         any
	}{
		{"/api/v1/bookings", `SELECT count(*) FILTER (WHERE status='CANCELLED'),count(*) FILTER (WHERE status='PENDING_PAYMENT'),count(*) FROM home_care_bookings WHERE patient_id=$1`, booking.CreateBookingRequest{HealthcareProviderID: sagaProvider, StartTime: start, EndTime: start.Add(time.Hour), ServiceAddress: "Jakarta"}},
		{"/api/v1/consultations", `SELECT count(*) FILTER (WHERE status='CANCELLED'),count(*) FILTER (WHERE status='PENDING_PAYMENT'),count(*) FROM consultations WHERE patient_id=$1`, consultation.CreateConsultationRequest{DoctorID: doctor, ScheduledStart: &start}},
	} {
		t.Run(tc.path, func(t *testing.T) {
			gateway.failNext = true
			const key = "checkout-retry-b6"
			first := s.doRequest(http.MethodPost, tc.path, tc.body, patient, key)
			if first.Code != http.StatusServiceUnavailable {
				t.Fatalf("first request: %d %s", first.Code, first.Body)
			}
			second := s.doRequest(http.MethodPost, tc.path, tc.body, patient, key)
			if second.Code != http.StatusCreated {
				t.Fatalf("retry: %d %s", second.Code, second.Body)
			}
			third := s.doRequest(http.MethodPost, tc.path, tc.body, patient, key)
			if third.Code != http.StatusCreated || third.Header().Get("X-Idempotency-Replayed") != "true" || third.Body.String() != second.Body.String() {
				t.Fatalf("successful retry was not replayed: %d %s", third.Code, third.Body)
			}
			var cancelled, pending, total int
			if err := s.env.PGPool.QueryRow(t.Context(), tc.counts, sagaPatient).Scan(&cancelled, &pending, &total); err != nil || cancelled != 1 || pending != 1 || total != 2 {
				t.Fatalf("cancelled=%d, pending=%d, total=%d: %v", cancelled, pending, total, err)
			}
		})
	}
}
