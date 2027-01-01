package booking_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"golang.org/x/crypto/bcrypt"

	paymentcontract "github.com/bridge-care/backend/internal/contracts/payment"
	"github.com/bridge-care/backend/internal/domain/booking"
	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/platform/authz"
	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/testutil"
)

type stubPaymentInitiator struct{}

func (s *stubPaymentInitiator) CreateSnapTransaction(_ context.Context, req *paymentcontract.CreateSnapTokenRequest) (*paymentcontract.CreateSnapTokenResponse, error) {
	return &paymentcontract.CreateSnapTokenResponse{
		OrderID:     req.OrderID,
		Token:       "snap-" + req.OrderID,
		RedirectURL: "https://app.sandbox.midtrans.com/snap/v2/vtweb/" + req.OrderID,
	}, nil
}

func jakartaTomorrowHour(hour int) time.Time {
	loc := time.FixedZone("Asia/Jakarta", 7*3600)
	now := time.Now().In(loc).Add(24 * time.Hour)
	return time.Date(now.Year(), now.Month(), now.Day(), hour, 0, 0, 0, loc)
}

func TestTimeRangeAndRatePricing(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	ctx := context.Background()
	if err := database.SeedAll(ctx, env.PGPool); err != nil {
		t.Fatalf("seed db error: %v", err)
	}

	svc := booking.NewService(booking.NewRepository(env.PGPool), env.RedisClient, &stubPaymentInitiator{})
	svc.SetAuditLogger(audit.NewAuditService(env.PGPool, "booking"))
	patientID := uuid.MustParse("60000000-0000-0000-0000-000000000006")
	nurseProviderID := uuid.MustParse("31000000-0000-0000-0000-000000000003")
	service1ID := uuid.MustParse("70000000-0000-0000-0000-000000000001")

	badMinStart := jakartaTomorrowHour(9).Add(30 * time.Minute)
	_, err := svc.CreateBooking(ctx, patientID, &booking.CreateBookingRequest{
		HealthcareProviderID: nurseProviderID, StartTime: badMinStart, EndTime: badMinStart.Add(time.Hour), ServiceAddress: "Jakarta",
	})
	if !errors.Is(err, booking.ErrInvalidTimeRange) {
		t.Fatalf("expected ErrInvalidTimeRange for half-hour start, got %v", err)
	}

	badWindowStart := jakartaTomorrowHour(17)
	_, err = svc.CreateBooking(ctx, patientID, &booking.CreateBookingRequest{
		HealthcareProviderID: nurseProviderID, StartTime: badWindowStart, EndTime: badWindowStart.Add(2 * time.Hour), ServiceAddress: "Jakarta",
	})
	if !errors.Is(err, booking.ErrInvalidTimeRange) {
		t.Fatalf("expected ErrInvalidTimeRange past 18:00 WIB, got %v", err)
	}

	start := jakartaTomorrowHour(10)
	res, err := svc.CreateBooking(ctx, patientID, &booking.CreateBookingRequest{
		HealthcareProviderID: nurseProviderID,
		ServiceID:            &service1ID,
		StartTime:            start,
		EndTime:              start.Add(2 * time.Hour),
		ServiceAddress:       "Jl. Sudirman No. 10, Jakarta",
	})
	if err != nil {
		t.Fatalf("create booking with service_id error: %v", err)
	}
	expected := decimal.NewFromInt(360000)
	if !res.TotalPrice.Equal(expected) {
		t.Fatalf("expected service rate total %s, got %s", expected, res.TotalPrice)
	}
}

func TestUnverifiedProviderRejected(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	ctx := context.Background()
	if err := database.SeedAll(ctx, env.PGPool); err != nil {
		t.Fatalf("seed db error: %v", err)
	}

	svc := booking.NewService(booking.NewRepository(env.PGPool), env.RedisClient, &stubPaymentInitiator{})
	svc.SetAuditLogger(audit.NewAuditService(env.PGPool, "booking"))
	patientID := uuid.MustParse("60000000-0000-0000-0000-000000000006")
	unverifiedNurseID := uuid.MustParse("31000000-0000-0000-0000-000000000033")

	start := jakartaTomorrowHour(9)
	_, err := svc.CreateBooking(ctx, patientID, &booking.CreateBookingRequest{
		HealthcareProviderID: unverifiedNurseID,
		StartTime:            start,
		EndTime:              start.Add(time.Hour),
		ServiceAddress:       "Jakarta",
	})
	if !errors.Is(err, booking.ErrProviderUnverified) {
		t.Fatalf("expected ErrProviderUnverified, got %v", err)
	}
}

func runConcurrentBookingAttempt(ctx context.Context, svc *booking.Service, patientID, providerID uuid.UUID, start time.Time) (int64, int64, int64) {
	var successCount, conflictCount, otherErr int64
	var wg sync.WaitGroup
	startSignal := make(chan struct{})
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-startSignal
			_, err := svc.CreateBooking(ctx, patientID, &booking.CreateBookingRequest{
				HealthcareProviderID: providerID, StartTime: start, EndTime: start.Add(2 * time.Hour), ServiceAddress: "Jl. Sudirman No. 1",
			})
			switch {
			case err == nil:
				atomic.AddInt64(&successCount, 1)
			case errors.Is(err, booking.ErrSlotAlreadyLocked):
				atomic.AddInt64(&conflictCount, 1)
			default:
				atomic.AddInt64(&otherErr, 1)
			}
		}()
	}
	close(startSignal)
	wg.Wait()
	return successCount, conflictCount, otherErr
}

func TestMultiBucketOverlapAndConcurrency(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	ctx := context.Background()
	if err := database.SeedAll(ctx, env.PGPool); err != nil {
		t.Fatalf("seed db error: %v", err)
	}

	svc := booking.NewService(booking.NewRepository(env.PGPool), env.RedisClient, &stubPaymentInitiator{})
	svc.SetAuditLogger(audit.NewAuditService(env.PGPool, "booking"))
	patientID := uuid.MustParse("60000000-0000-0000-0000-000000000006")
	nurseProviderID := uuid.MustParse("31000000-0000-0000-0000-000000000003")

	slotStart := jakartaTomorrowHour(9)
	okCount, confCount, errCount := runConcurrentBookingAttempt(ctx, svc, patientID, nurseProviderID, slotStart)
	if okCount != 1 || confCount != 19 || errCount != 0 {
		t.Fatalf("unexpected concurrent result success=%d conflict=%d other=%d", okCount, confCount, errCount)
	}

	overlapStart := jakartaTomorrowHour(10)
	if _, err := svc.CreateBooking(ctx, patientID, &booking.CreateBookingRequest{
		HealthcareProviderID: nurseProviderID, StartTime: overlapStart, EndTime: overlapStart.Add(2 * time.Hour), ServiceAddress: "Jl. Sudirman No. 2",
	}); !errors.Is(err, booking.ErrSlotAlreadyLocked) {
		t.Fatalf("expected 10:00-12:00 overlap against 09:00-11:00 to fail, got %v", err)
	}

	slots, err := svc.GetProviderSlots(ctx, nurseProviderID, slotStart.Format("2006-01-02"))
	if err != nil || len(slots.Slots) != 10 {
		t.Fatalf("expected 10 hourly slots, got %d err=%v", len(slots.Slots), err)
	}
	if slots.Slots[1].IsAvailable || slots.Slots[2].IsAvailable || !slots.Slots[0].IsAvailable {
		t.Fatalf("unexpected slot availability flags: 08=%v 09=%v 10=%v", slots.Slots[0].IsAvailable, slots.Slots[1].IsAvailable, slots.Slots[2].IsAvailable)
	}
}

func verifySummaryAndCompletion(ctx context.Context, t *testing.T, svc *booking.Service, nurseSub authz.Subject, bookingID uuid.UUID) {
	t.Helper()
	summary, err := svc.CreateActionSummary(ctx, nurseSub, bookingID, &booking.CreateSummaryRequest{
		BloodPressure: "120/80 mmHg", HeartRateBPM: 76, TemperatureCelsius: decimal.RequireFromString("36.7"), ClinicalNotes: "Luka bersih",
	})
	if err != nil || summary.BookingID != bookingID {
		t.Fatalf("create summary error: %v", err)
	}
	if _, err := svc.CreateActionSummary(ctx, nurseSub, bookingID, &booking.CreateSummaryRequest{
		BloodPressure: "120/80 mmHg", HeartRateBPM: 76, TemperatureCelsius: decimal.RequireFromString("36.7"), ClinicalNotes: "Duplikat",
	}); !errors.Is(err, booking.ErrSummaryAlreadyExists) {
		t.Fatalf("expected ErrSummaryAlreadyExists, got %v", err)
	}
	if _, err := svc.MutateBookingStatus(ctx, nurseSub, bookingID, "COMPLETED"); err != nil {
		t.Fatalf("complete booking error: %v", err)
	}
}

func TestBookingStatusLifecycleAndSummary(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	ctx := context.Background()
	if err := database.SeedAll(ctx, env.PGPool); err != nil {
		t.Fatalf("seed db error: %v", err)
	}

	svc := booking.NewService(booking.NewRepository(env.PGPool), env.RedisClient, &stubPaymentInitiator{})
	svc.SetAuditLogger(audit.NewAuditService(env.PGPool, "booking"))
	patientID := uuid.MustParse("60000000-0000-0000-0000-000000000006")
	nurseUserID := uuid.MustParse("30000000-0000-0000-0000-000000000003")
	nurseProviderID := uuid.MustParse("31000000-0000-0000-0000-000000000003")
	otherUserID := uuid.New()
	createExtraPatient(ctx, t, env, otherUserID)

	start := jakartaTomorrowHour(14)
	created, err := svc.CreateBooking(ctx, patientID, &booking.CreateBookingRequest{
		HealthcareProviderID: nurseProviderID, StartTime: start, EndTime: start.Add(time.Hour), ServiceAddress: "Jakarta",
	})
	if err != nil {
		t.Fatalf("create booking error: %v", err)
	}
	if _, err := svc.GetBookingAuthorized(ctx, authz.Subject{UserID: otherUserID, Role: "PATIENT"}, created.BookingID); !errors.Is(err, authz.ErrAccessDenied) {
		t.Fatalf("expected ErrAccessDenied on IDOR read, got %v", err)
	}
	if _, err := env.PGPool.Exec(ctx, "UPDATE home_care_bookings SET status = 'CONFIRMED' WHERE id = $1", created.BookingID); err != nil {
		t.Fatalf("confirm booking error: %v", err)
	}

	nurseSub := authz.Subject{UserID: nurseUserID, ProviderID: &nurseProviderID, Role: "NURSE", IsVerified: true}
	for _, nextStatus := range []string{"IN_TRANSIT", "IN_SERVICE"} {
		if _, err := svc.MutateBookingStatus(ctx, nurseSub, created.BookingID, nextStatus); err != nil {
			t.Fatalf("mutate status to %s error: %v", nextStatus, err)
		}
	}
	verifySummaryAndCompletion(ctx, t, svc, nurseSub, created.BookingID)

	if _, err := svc.CreateBooking(ctx, patientID, &booking.CreateBookingRequest{
		HealthcareProviderID: nurseProviderID, StartTime: start, EndTime: start.Add(time.Hour), ServiceAddress: "Jakarta",
	}); !errors.Is(err, booking.ErrSlotAlreadyLocked) {
		t.Fatalf("expected completed slot locked, got %v", err)
	}
}

type failingPaymentInitiator struct{}

func (f *failingPaymentInitiator) CreateSnapTransaction(_ context.Context, _ *paymentcontract.CreateSnapTokenRequest) (*paymentcontract.CreateSnapTokenResponse, error) {
	return nil, errors.New("gateway down")
}

func TestSnapFailureRollbackAndSummaryValidation(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	ctx := context.Background()
	if err := database.SeedAll(ctx, env.PGPool); err != nil {
		t.Fatalf("seed db error: %v", err)
	}
	svc := booking.NewService(booking.NewRepository(env.PGPool), env.RedisClient, &failingPaymentInitiator{})
	patientID := uuid.MustParse("60000000-0000-0000-0000-000000000006")
	nurseProviderID := uuid.MustParse("31000000-0000-0000-0000-000000000003")

	start := jakartaTomorrowHour(8)
	if _, err := svc.CreateBooking(ctx, patientID, &booking.CreateBookingRequest{
		HealthcareProviderID: nurseProviderID, StartTime: start, EndTime: start.Add(time.Hour), ServiceAddress: "Jakarta",
	}); err == nil {
		t.Fatalf("expected error when snap initiator fails")
	}
	key := fmt.Sprintf("lock:slot:%s:%d", nurseProviderID, start.UTC().Unix())
	if exists, _ := env.RedisClient.Exists(ctx, key).Result(); exists != 0 {
		t.Fatalf("expected slot Redis lock released after snap initiation failure")
	}

	missingService := uuid.New()
	if _, err := svc.CreateBooking(ctx, patientID, &booking.CreateBookingRequest{
		HealthcareProviderID: nurseProviderID, ServiceID: &missingService, StartTime: start, EndTime: start.Add(time.Hour), ServiceAddress: "Jakarta",
	}); !errors.Is(err, booking.ErrServiceNotFound) {
		t.Fatalf("expected ErrServiceNotFound, got %v", err)
	}

	unlinkedServiceID := uuid.MustParse("70000000-0000-0000-0000-000000000002")
	if _, err := svc.CreateBooking(ctx, patientID, &booking.CreateBookingRequest{
		HealthcareProviderID: nurseProviderID, ServiceID: &unlinkedServiceID, StartTime: start, EndTime: start.Add(time.Hour), ServiceAddress: "Jakarta",
	}); !errors.Is(err, booking.ErrValidation) {
		t.Fatalf("expected ErrValidation for unlinked provider service, got %v", err)
	}

	pastStart := jakartaTomorrowHour(9).Add(-48 * time.Hour)
	if _, err := svc.CreateBooking(ctx, patientID, &booking.CreateBookingRequest{
		HealthcareProviderID: nurseProviderID, StartTime: pastStart, EndTime: pastStart.Add(time.Hour), ServiceAddress: "Jakarta",
	}); !errors.Is(err, booking.ErrInvalidTimeRange) {
		t.Fatalf("expected ErrInvalidTimeRange for past slot, got %v", err)
	}

	if err := authz.NewEvaluator().Authorize(
		authz.Subject{UserID: uuid.New(), Role: "DISPATCHER"},
		authz.Resource{Type: "booking", OwnerID: patientID, AssignedProviderID: &nurseProviderID, Status: "CONFIRMED"},
		authz.ActionRead,
	); !errors.Is(err, authz.ErrAccessDenied) {
		t.Fatalf("expected DISPATCHER denied reading booking PHI, got %v", err)
	}

	confirmedStart := jakartaTomorrowHour(15)
	confirmedSvc := booking.NewService(booking.NewRepository(env.PGPool), env.RedisClient, &stubPaymentInitiator{})
	cb, err := confirmedSvc.CreateBooking(ctx, patientID, &booking.CreateBookingRequest{
		HealthcareProviderID: nurseProviderID, StartTime: confirmedStart, EndTime: confirmedStart.Add(time.Hour), ServiceAddress: "Jakarta",
	})
	if err != nil {
		t.Fatalf("create confirmed booking test failed: %v", err)
	}
	_, _ = env.PGPool.Exec(ctx, "UPDATE home_care_bookings SET status = 'CONFIRMED' WHERE id = $1", cb.BookingID)
	cancelRes, err := confirmedSvc.MutateBookingStatus(ctx, authz.Subject{UserID: patientID, Role: "PATIENT"}, cb.BookingID, "CANCELLED")
	if err != nil || cancelRes.CurrentStatus != "REQUIRES_REFUND" {
		t.Fatalf("expected cancelling CONFIRMED booking to yield REQUIRES_REFUND, got res=%+v err=%v", cancelRes, err)
	}

	nurseSub := authz.Subject{UserID: uuid.MustParse("30000000-0000-0000-0000-000000000003"), ProviderID: &nurseProviderID, Role: "NURSE", IsVerified: true}
	_, _ = env.PGPool.Exec(ctx, "UPDATE home_care_bookings SET status = 'IN_SERVICE' WHERE patient_id = $1", patientID)
	var bID uuid.UUID
	_ = env.PGPool.QueryRow(ctx, "SELECT id FROM home_care_bookings WHERE patient_id = $1 LIMIT 1", patientID).Scan(&bID)
	badO2 := 150
	if _, err := svc.CreateActionSummary(ctx, nurseSub, bID, &booking.CreateSummaryRequest{
		BloodPressure: "120/80", HeartRateBPM: 75, TemperatureCelsius: decimal.RequireFromString("36.5"), OxygenSaturation: &badO2, ClinicalNotes: "Note",
	}); !errors.Is(err, booking.ErrValidation) {
		t.Fatalf("expected ErrValidation for invalid oxygen saturation, got %v", err)
	}
}

func createExtraPatient(ctx context.Context, t *testing.T, env *testutil.TestEnv, id uuid.UUID) {
	t.Helper()
	hash, _ := bcrypt.GenerateFromPassword([]byte("Pass1234!"), bcrypt.MinCost)
	_, err := env.PGPool.Exec(
		ctx,
		"INSERT INTO users (id, email, password_hash, full_name, phone_number, role, is_active) VALUES ($1, $2, $3, 'Other', $4, 'PATIENT', true)",
		id, fmt.Sprintf("other-%s@bridgecare.id", id.String()[:8]), string(hash), fmt.Sprintf("+62819%s", id.String()[:8]),
	)
	if err != nil {
		t.Fatalf("insert extra patient error: %v", err)
	}
	testutil.CopyIdentityFixtures(t, env)
}
