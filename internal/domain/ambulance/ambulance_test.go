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

	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-barrier
			res, err := svc.CreateRequest(ctx, patientID, &ambulance.CreateAmbulanceRequest{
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
				mu.Unlock()
			} else if res.Status == "NO_FLEET_AVAILABLE" {
				atomic.AddInt64(&noFleetCount, 1)
			}
		}()
	}
	close(barrier)
	wg.Wait()

	if assignedCount != 2 || noFleetCount != 3 || len(assignedFleets) != 2 {
		t.Fatalf("expected 2 unique fleets assigned and 3 NO_FLEET_AVAILABLE, got assigned=%d noFleet=%d unique=%d", assignedCount, noFleetCount, len(assignedFleets))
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

	time.Sleep(20 * time.Millisecond)
	if _, err := svc.SubmitDriverLocation(ctx, driverSub, -6.1920, 106.8420); err != nil {
		t.Fatalf("submit driver location 1 failed: %v", err)
	}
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
}
