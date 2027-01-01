package e2e_test

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/domain/auth"
	"github.com/bridge-care/backend/internal/domain/booking"
	"github.com/bridge-care/backend/internal/domain/consultation"
	"github.com/bridge-care/backend/internal/platform/identitycopy"
)

func TestNewPatientOrdersWaitForIdentityRelay(t *testing.T) {
	s := setupE2EOrders(t)
	credentials := auth.RegisterPatientRequest{Email: "relay.patient@example.net", Password: "Password123!", FullName: "Pasien Relay", PhoneNumber: "+6281187654321"}
	reg := s.doRequest(http.MethodPost, "/api/v1/auth/register/patient", credentials, "")
	if reg.Code != http.StatusCreated {
		t.Fatalf("register patient: %d %s", reg.Code, reg.Body)
	}
	bearer := s.loginE2EUser(t, credentials.Email, credentials.Password)
	start := tomorrowJakartaHour(10)
	for start.Weekday() == time.Saturday || start.Weekday() == time.Sunday {
		start = start.AddDate(0, 0, 1)
	}
	bookingRequest := booking.CreateBookingRequest{
		HealthcareProviderID: uuid.MustParse("31000000-0000-0000-0000-000000000003"), StartTime: start, EndTime: start.Add(time.Hour), ServiceAddress: "Jakarta",
	}
	consultationRequest := consultation.CreateConsultationRequest{
		DoctorID: uuid.MustParse("21000000-0000-0000-0000-000000000002"), ScheduledStart: &start,
	}
	requests := map[string]any{
		"/api/v1/bookings":      bookingRequest,
		"/api/v1/consultations": consultationRequest,
	}
	sendOrders := func(want int) {
		t.Helper()
		var wg sync.WaitGroup
		for path, body := range requests {
			wg.Go(func() {
				rec := s.doRequest(http.MethodPost, path, body, bearer)
				if rec.Code != want || want == http.StatusServiceUnavailable && !strings.Contains(rec.Body.String(), `"code":"SERVICE_UNAVAILABLE"`) {
					t.Errorf("%s: expected %d, got %d: %s", path, want, rec.Code, rec.Body)
				}
			})
		}
		wg.Wait()
	}
	sendOrders(http.StatusServiceUnavailable)
	assertNoNewPatientOrders(t, s, bookingRequest, consultationRequest)
	ctx, cancel := context.WithCancel(t.Context())
	finished := make(chan struct{})
	started := make(chan error, 1)
	timer := time.AfterFunc(250*time.Millisecond, func() {
		defer close(finished)
		stop, err := identitycopy.Start(ctx, s.env.PGPool, "")
		started <- err
		if stop != nil {
			<-ctx.Done()
			stop()
		}
	})
	defer func() {
		cancel()
		if !timer.Stop() {
			<-finished
		}
	}()
	sendOrders(http.StatusCreated)
	if err := <-started; err != nil {
		t.Fatal(err)
	}
}

func assertNoNewPatientOrders(t *testing.T, s *e2eSuite, b booking.CreateBookingRequest, c consultation.CreateConsultationRequest) {
	t.Helper()
	var orders int
	if err := s.env.PGPool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM home_care_bookings) + (SELECT count(*) FROM consultations) + (SELECT count(*) FROM payments)`).Scan(&orders); err != nil || orders != 0 {
		t.Errorf("expected no persisted orders or payments, got %d: %v", orders, err)
	}
	keys := booking.SlotLockKeys(b.HealthcareProviderID, b.StartTime, b.EndTime)
	if held, err := s.env.RedisClient.Exists(t.Context(), keys...).Result(); err != nil || held != 0 {
		t.Errorf("expected no Redis slot locks, got %d: %v", held, err)
	}
	var available bool
	lockKey := consultation.DoctorQuotaLockKey(c.DoctorID, *c.ScheduledStart)
	if err := s.env.PGPool.QueryRow(t.Context(), `SELECT pg_try_advisory_xact_lock($1)`, lockKey).Scan(&available); err != nil || !available {
		t.Errorf("expected consultation quota lock to be available: %v", err)
	}
}
