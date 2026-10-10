package ambulance

import (
	"context"
	"testing"

	"github.com/google/uuid"
)

type mockAmbulanceRepo struct {
	fleet     *Fleet
	locked    bool
	telemetry []float64
}

func (m *mockAmbulanceRepo) FindAndLockNearestFleet(ctx context.Context, lon float64, lat float64) (*Fleet, string, string, error) {
	if m.fleet == nil {
		return nil, "", "", ErrNoFleetAvailable
	}
	m.locked = true
	return m.fleet, "Driver Agus", "+6281234567890", nil
}

func (m *mockAmbulanceRepo) CreateRequest(ctx context.Context, req *Request) error {
	return nil
}

func (m *mockAmbulanceRepo) GetRequestByID(ctx context.Context, id uuid.UUID) (*Request, *AssignedFleetDetails, error) {
	return nil, nil, nil
}

func (m *mockAmbulanceRepo) UpdateRequestStatus(ctx context.Context, id uuid.UUID, status string) error {
	return nil
}

func (m *mockAmbulanceRepo) InsertTelemetry(ctx context.Context, fleetID uuid.UUID, lat float64, lon float64) error {
	m.telemetry = append(m.telemetry, lat, lon)
	return nil
}

func (m *mockAmbulanceRepo) GetFleetByDriverID(ctx context.Context, driverID uuid.UUID) (*Fleet, error) {
	if m.fleet != nil {
		return m.fleet, nil
	}
	return nil, ErrFleetNotFound
}

func TestOperationalAreaValidation(t *testing.T) {
	repo := &mockAmbulanceRepo{}
	svc := NewService(repo)

	validReq := &CreateAmbulanceRequest{
		PickupAddress:   "Monas, Jakarta Pusat",
		PickupLatitude:  -6.1754,
		PickupLongitude: 106.8272,
	}

	_, err := svc.CreateRequest(context.Background(), uuid.New(), validReq)
	if err != nil && err != ErrNoFleetAvailable {
		t.Fatalf("unexpected error: %v", err)
	}

	outOfBoundsReq := &CreateAmbulanceRequest{
		PickupAddress:   "Bandung City",
		PickupLatitude:  -6.9175,
		PickupLongitude: 107.6191,
	}

	_, err = svc.CreateRequest(context.Background(), uuid.New(), outOfBoundsReq)
	if err != ErrOutOfServiceArea {
		t.Fatalf("expected ErrOutOfServiceArea, got %v", err)
	}
}

func TestSuccessfulFleetDispatch(t *testing.T) {
	lat := -6.1800
	lon := 106.8300
	fleet := &Fleet{
		ID:                 uuid.New(),
		VehiclePlateNumber: "B 1234 EM",
		ModelName:          "HiAce",
		DriverID:           uuid.New(),
		OperationalStatus:  "AVAILABLE",
		IsActive:           true,
		Latitude:           &lat,
		Longitude:          &lon,
	}

	repo := &mockAmbulanceRepo{fleet: fleet}
	svc := NewService(repo)

	req := &CreateAmbulanceRequest{
		PickupAddress:   "Menteng",
		PickupLatitude:  -6.1900,
		PickupLongitude: 106.8400,
	}

	res, err := svc.CreateRequest(context.Background(), uuid.New(), req)
	if err != nil {
		t.Fatalf("unexpected dispatch error: %v", err)
	}

	if res.Status != "FLEET_ASSIGNED" {
		t.Fatalf("expected status FLEET_ASSIGNED, got %s", res.Status)
	}

	if res.AssignedFleet == nil || res.AssignedFleet.VehiclePlateNumber != "B 1234 EM" {
		t.Fatalf("unexpected assigned fleet: %+v", res.AssignedFleet)
	}
}
