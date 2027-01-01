package ambulance_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/domain/ambulance"
	"github.com/bridge-care/backend/internal/domain/payment"
	"github.com/bridge-care/backend/internal/platform/authz"
	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/platform/identitycopy"
	"github.com/bridge-care/backend/internal/platform/realtime"
	"github.com/bridge-care/backend/internal/testutil"
)

type stubAmbulanceSnap struct{}

func (s *stubAmbulanceSnap) CreateTransaction(_ context.Context, req *payment.CreateSnapTokenRequest) (*payment.CreateSnapTokenResponse, error) {
	return &payment.CreateSnapTokenResponse{
		OrderID:     req.OrderID,
		Token:       "snap-" + req.OrderID,
		RedirectURL: "https://app.sandbox.midtrans.com/snap/v2/vtweb/" + req.OrderID,
	}, nil
}

func (s *stubAmbulanceSnap) CreateSnapTransaction(ctx context.Context, req *payment.CreateSnapTokenRequest) (*payment.CreateSnapTokenResponse, error) {
	return s.CreateTransaction(ctx, req)
}

func TestGeospatialHelpersPureGo(t *testing.T) {
	svc := ambulance.NewService(nil, nil, nil, nil, &config.Config{})
	if !svc.ValidateCoverageFallback(-6.1912, 106.8415) {
		t.Fatalf("expected Menteng Jakarta inside fallback DKI polygon")
	}
	if svc.ValidateCoverageFallback(-6.9175, 107.6191) {
		t.Fatalf("expected Bandung outside fallback DKI polygon")
	}
	if ambulance.PointInPolygon(0, 0, []ambulance.GeoPoint{{Lat: 0, Lon: 0}}) {
		t.Fatalf("expected degenerate polygon to return false")
	}

	dist := ambulance.HaversineKM(-6.195000, 106.839000, -6.191200, 106.841500)
	if dist <= 0.3 || dist >= 1.0 {
		t.Fatalf("unexpected haversine distance in km: %f", dist)
	}
	if eta := ambulance.EstimateETAMinutes(dist); eta != 1 {
		t.Fatalf("expected minimum 1 min ETA, got %d", eta)
	}
	if eta := ambulance.EstimateETAMinutes(40.0); eta != 60 {
		t.Fatalf("expected 60 min ETA for 40km, got %d", eta)
	}

	pts := []ambulance.TelemetryPoint{
		{Latitude: -6.2000, Longitude: 106.8000, RecordedAt: time.Now()},
		{Latitude: -6.2100, Longitude: 106.8100, RecordedAt: time.Now().Add(time.Minute)},
	}
	accum := ambulance.AccumulateTelemetryDistanceKM(pts)
	if accum.LessThanOrEqual(decimal.Zero) {
		t.Fatalf("expected positive accumulated distance, got %s", accum.String())
	}
	if !ambulance.IsRecentLocation(time.Now().Add(-5*time.Second), time.Minute) {
		t.Fatalf("expected recent location true")
	}
}

func TestPostGISCoverageValidationAndConcurrentSkipLockedDispatch(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	ctx := context.Background()
	if err := database.SeedAll(ctx, env.PGPool); err != nil {
		t.Fatalf("seed db error: %v", err)
	}

	cfg := &config.Config{MidtransServerKey: "test-server-key"}
	paySvc := payment.NewService(payment.NewRepository(env.PGPool), cfg, env.RedisClient, &stubAmbulanceSnap{})
	svc := ambulance.NewService(ambulance.NewRepository(env.PGPool), env.RedisClient, paySvc, realtime.NewBroker(env.RedisClient), cfg)
	patientID := uuid.MustParse("60000000-0000-0000-0000-000000000006")

	if _, err := svc.CreateRequest(ctx, patientID, &ambulance.CreateAmbulanceRequest{
		PickupAddress:   "Bandung",
		PickupLatitude:  -6.9175,
		PickupLongitude: 107.6191,
	}); !errors.Is(err, ambulance.ErrOutOfServiceArea) {
		t.Fatalf("expected ErrOutOfServiceArea for Bandung, got %v", err)
	}

	var assignedCount, noFleetCount int64
	var mu sync.Mutex
	assignedFleets := make(map[uuid.UUID]bool)
	var wg sync.WaitGroup
	barrier := make(chan struct{})

	patientIDs := make([]uuid.UUID, 5)
	for i := range patientIDs {
		pid := uuid.New()
		patientIDs[i] = pid
		_, err := env.PGPool.Exec(ctx, `
			INSERT INTO users (id, email, password_hash, full_name, phone_number, role, is_active)
			VALUES ($1, $2, 'xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx', 'Amb Test', $3, 'PATIENT', true)
		`, pid, "amb.test."+pid.String()[:8]+"@bridgecare.id", "+62818"+pid.String()[:7])
		if err != nil {
			t.Fatalf("insert test patient error: %v", err)
		}
	}

	testutil.CopyIdentityFixtures(t, env)
	var assignedPatientID uuid.UUID
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func(pid uuid.UUID) {
			defer wg.Done()
			<-barrier
			res, err := svc.CreateRequest(ctx, pid, &ambulance.CreateAmbulanceRequest{
				PickupAddress:           "Menteng, Jakarta Pusat",
				PickupLatitude:          -6.1912,
				PickupLongitude:         106.8415,
				DestinationHospitalName: "RSUP Cipto Mangunkusumo",
			})
			if err != nil {
				t.Errorf("unexpected dispatch error: %v", err)
				return
			}
			if res.Status == "FLEET_ASSIGNED" && res.AssignedFleet != nil {
				atomic.AddInt64(&assignedCount, 1)
				mu.Lock()
				assignedFleets[res.AssignedFleet.FleetID] = true
				assignedPatientID = pid
				mu.Unlock()
			} else if res.Status == "NO_FLEET_AVAILABLE" {
				atomic.AddInt64(&noFleetCount, 1)
			}
		}(patientIDs[i])
	}
	close(barrier)
	wg.Wait()

	if assignedCount != 2 || noFleetCount != 3 || len(assignedFleets) != 2 {
		t.Fatalf("expected 2 unique fleets assigned and 3 NO_FLEET_AVAILABLE, got assigned=%d noFleet=%d unique=%d", assignedCount, noFleetCount, len(assignedFleets))
	}

	if _, err := svc.CreateRequest(ctx, assignedPatientID, &ambulance.CreateAmbulanceRequest{
		PickupAddress:   "Menteng, Jakarta Pusat",
		PickupLatitude:  -6.1912,
		PickupLongitude: 106.8415,
	}); !errors.Is(err, ambulance.ErrActiveRequestExists) {
		t.Fatalf("expected ErrActiveRequestExists for duplicate active request by same patient, got %v", err)
	}
}

func TestTelemetryIsolationAndPostServicePaymentLifecycle(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	ctx := context.Background()
	if err := database.SeedAll(ctx, env.PGPool); err != nil {
		t.Fatalf("seed db error: %v", err)
	}

	cfg := &config.Config{MidtransServerKey: "test-amb-key"}
	paySvc := payment.NewService(payment.NewRepository(env.PGPool), cfg, env.RedisClient, &stubAmbulanceSnap{})
	svc := ambulance.NewService(ambulance.NewRepository(env.PGPool), env.RedisClient, paySvc, realtime.NewBroker(env.RedisClient), cfg)

	patientID := uuid.MustParse("60000000-0000-0000-0000-000000000006")
	driver1ID := uuid.MustParse("40000000-0000-0000-0000-000000000004")
	driver2ID := uuid.MustParse("50000000-0000-0000-0000-000000000005")

	res, err := svc.CreateRequest(ctx, patientID, &ambulance.CreateAmbulanceRequest{
		PickupAddress:           "Menteng, Jakarta Pusat",
		PickupLatitude:          -6.1912,
		PickupLongitude:         106.8415,
		DestinationHospitalName: "RSUP Cipto Mangunkusumo",
	})
	if err != nil || res.Status != "FLEET_ASSIGNED" || res.AssignedFleet == nil {
		t.Fatalf("expected fleet assigned, got %+v err=%v", res, err)
	}
	fleetID := res.AssignedFleet.FleetID
	driverSub := authz.Subject{UserID: driver1ID, Role: "AMBULANCE_DRIVER"}
	if fleetID == uuid.MustParse("51000000-0000-0000-0000-000000000005") {
		driverSub.UserID = driver2ID
	}

	if _, err := svc.UpdateStatus(ctx, driverSub, res.RequestID, "ARRIVED_HOSPITAL"); !errors.Is(err, ambulance.ErrInvalidTransition) {
		t.Fatalf("expected ErrInvalidTransition skipping steps, got %v", err)
	}

	for _, next := range []string{"EN_ROUTE_PICKUP", "ON_SCENE", "EN_ROUTE_HOSPITAL"} {
		if _, err := svc.UpdateStatus(ctx, driverSub, res.RequestID, next); err != nil {
			t.Fatalf("transition to %s failed: %v", next, err)
		}
	}

	var fleetUpdatedBefore time.Time
	var fleetLatBefore float64
	_ = env.PGPool.QueryRow(ctx, "SELECT updated_at, latitude FROM ambulance_fleets WHERE id = $1", fleetID).Scan(&fleetUpdatedBefore, &fleetLatBefore)

	if _, err := svc.SubmitDriverLocation(ctx, driverSub, -6.1920, 106.8420); err != nil {
		t.Fatalf("submit driver location 1 failed: %v", err)
	}
	if _, err := svc.SubmitDriverLocation(ctx, driverSub, -6.2050, 106.8550); !errors.Is(err, ambulance.ErrValidation) {
		t.Fatalf("expected unrealistic telemetry speed spike rejected, got %v", err)
	}
	_, _ = env.PGPool.Exec(ctx, "UPDATE ambulance_telemetry_locations SET recorded_at = NOW() - INTERVAL '3 minutes' WHERE fleet_id = $1", fleetID)
	if _, err := svc.SubmitDriverLocation(ctx, driverSub, -6.2050, 106.8550); err != nil {
		t.Fatalf("submit driver location 2 failed: %v", err)
	}

	var fleetUpdatedAfter time.Time
	var fleetLatAfter float64
	var opStatusDuring string
	_ = env.PGPool.QueryRow(ctx, "SELECT updated_at, latitude, operational_status::text FROM ambulance_fleets WHERE id = $1", fleetID).Scan(&fleetUpdatedAfter, &fleetLatAfter, &opStatusDuring)
	if !fleetUpdatedAfter.Equal(fleetUpdatedBefore) || fleetLatAfter != fleetLatBefore || opStatusDuring != "DISPATCHED" {
		t.Fatalf("expected ambulance_fleets untouched and DISPATCHED during active telemetry (ISSUE-B03), before=%v after=%v status=%s", fleetUpdatedBefore, fleetUpdatedAfter, opStatusDuring)
	}

	if _, err := env.PGPool.Exec(ctx, `DELETE FROM ambulance_users WHERE id = $1`, patientID); err != nil {
		t.Fatal(err)
	}
	outsider := authz.Subject{UserID: uuid.New(), Role: "AMBULANCE_DRIVER"}
	for _, requestID := range []uuid.UUID{res.RequestID, uuid.New()} {
		if _, err := svc.UpdateStatus(ctx, outsider, requestID, "ARRIVED_HOSPITAL"); !errors.Is(err, authz.ErrAccessDenied) {
			t.Fatalf("expected authorization rejection before contact lookup, got %v", err)
		}
	}
	if _, err := svc.UpdateStatus(ctx, driverSub, res.RequestID, "ARRIVED_HOSPITAL"); !errors.Is(err, identitycopy.ErrNotReady) {
		t.Fatalf("missing projection should prevent final transition, got %v", err)
	}
	var statusWhileMissing string
	if err := env.PGPool.QueryRow(ctx, `SELECT status::text FROM ambulance_requests WHERE id = $1`, res.RequestID).Scan(&statusWhileMissing); err != nil || statusWhileMissing != "EN_ROUTE_HOSPITAL" {
		t.Fatalf("transition was committed without patient contact: %q %v", statusWhileMissing, err)
	}
	testutil.CopyIdentityFixtures(t, env)

	arrivedRes, err := svc.UpdateStatus(ctx, driverSub, res.RequestID, "ARRIVED_HOSPITAL")
	if err != nil {
		t.Fatalf("transition to ARRIVED_HOSPITAL failed: %v", err)
	}
	if arrivedRes.TotalFare.LessThanOrEqual(decimal.NewFromInt(150000)) || arrivedRes.PaymentDetails == nil {
		t.Fatalf("expected post-service fare > base_fare and payment details, got %+v", arrivedRes)
	}

	var opStatusAfter string
	_ = env.PGPool.QueryRow(ctx, "SELECT operational_status::text FROM ambulance_fleets WHERE id = $1", fleetID).Scan(&opStatusAfter)
	if opStatusAfter != "AVAILABLE" {
		t.Fatalf("expected fleet released to AVAILABLE at ARRIVED_HOSPITAL, got %s", opStatusAfter)
	}

	var payCount int
	_ = env.PGPool.QueryRow(ctx, "SELECT COUNT(*) FROM payments WHERE order_id = $1 AND ambulance_request_id = $2", arrivedRes.PaymentDetails.OrderID, res.RequestID).Scan(&payCount)
	if payCount != 1 {
		t.Fatalf("expected persisted payment row for post-service billing, count=%d", payCount)
	}

	if _, err := svc.UpdateStatus(ctx, driverSub, res.RequestID, "COMPLETED"); !errors.Is(err, authz.ErrAccessDenied) {
		t.Fatalf("expected ErrAccessDenied for driver completing ARRIVED_HOSPITAL, got %v", err)
	}
	if _, err := svc.UpdateStatus(ctx, authz.Subject{UserID: uuid.New(), Role: "DISPATCHER"}, res.RequestID, "COMPLETED"); !errors.Is(err, authz.ErrAccessDenied) {
		t.Fatalf("expected ErrAccessDenied for dispatcher completing ARRIVED_HOSPITAL, got %v", err)
	}
	adminSub := authz.Subject{UserID: uuid.MustParse("10000000-0000-0000-0000-000000000001"), Role: "ADMIN"}
	if _, err := svc.UpdateStatus(ctx, adminSub, res.RequestID, "COMPLETED"); !errors.Is(err, ambulance.ErrInvalidTransition) {
		t.Fatalf("expected admin denied COMPLETED without SETTLEMENT payment, got %v", err)
	}
	_, _ = env.PGPool.Exec(ctx, "UPDATE payments SET transaction_status = 'SETTLEMENT' WHERE order_id = $1", arrivedRes.PaymentDetails.OrderID)
	if _, err := svc.UpdateStatus(ctx, adminSub, res.RequestID, "COMPLETED"); err != nil {
		t.Fatalf("expected admin COMPLETED allowed after SETTLEMENT, got %v", err)
	}
}
