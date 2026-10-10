package ambulance

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

var (
	ErrOutOfServiceArea = errors.New("coordinates provided are outside the operational bounding box")
)

type Service interface {
	CreateRequest(ctx context.Context, patientID uuid.UUID, req *CreateAmbulanceRequest) (*CreateAmbulanceResponse, error)
	GetRequest(ctx context.Context, id uuid.UUID) (*Request, *AssignedFleetDetails, error)
	SubmitDriverLocation(ctx context.Context, driverID uuid.UUID, lat float64, lon float64) error
	UpdateStatus(ctx context.Context, id uuid.UUID, status string) error
}

type ambulanceService struct {
	repo Repository
}

func NewService(repo Repository) Service {
	return &ambulanceService{repo: repo}
}

func (s *ambulanceService) isWithinOperationalArea(lat float64, lon float64) bool {
	return lat >= -6.40 && lat <= -6.05 && lon >= 106.60 && lon <= 107.05
}

func (s *ambulanceService) CreateRequest(ctx context.Context, patientID uuid.UUID, req *CreateAmbulanceRequest) (*CreateAmbulanceResponse, error) {
	if !s.isWithinOperationalArea(req.PickupLatitude, req.PickupLongitude) {
		return nil, ErrOutOfServiceArea
	}

	fleet, driverName, driverPhone, err := s.repo.FindAndLockNearestFleet(ctx, req.PickupLongitude, req.PickupLatitude)
	if err != nil && !errors.Is(err, ErrNoFleetAvailable) {
		return nil, err
	}

	now := time.Now()
	requestID := uuid.New()
	code := fmt.Sprintf("AMB-%s-%s", now.Format("20060102"), requestID.String()[:8])

	status := "FLEET_ASSIGNED"
	var assignedFleetID *uuid.UUID
	var assignedDetails *AssignedFleetDetails

	if errors.Is(err, ErrNoFleetAvailable) {
		status = "NO_FLEET_AVAILABLE"
	} else if fleet != nil {
		assignedFleetID = &fleet.ID
		fLat := 0.0
		fLon := 0.0
		if fleet.Latitude != nil {
			fLat = *fleet.Latitude
		}
		if fleet.Longitude != nil {
			fLon = *fleet.Longitude
		}

		assignedDetails = &AssignedFleetDetails{
			FleetID:                 fleet.ID,
			VehiclePlateNumber:      fleet.VehiclePlateNumber,
			DriverName:              driverName,
			DriverPhone:             driverPhone,
			CurrentLatitude:         fLat,
			CurrentLongitude:        fLon,
			EstimatedArrivalMinutes: 8,
		}
	}

	distKM := 5.0
	r := &Request{
		ID:                      requestID,
		RequestCode:             code,
		PatientID:               patientID,
		AssignedFleetID:         assignedFleetID,
		PickupAddress:           req.PickupAddress,
		PickupLatitude:          req.PickupLatitude,
		PickupLongitude:         req.PickupLongitude,
		DestinationHospitalName: &req.DestinationHospitalName,
		Status:                  status,
		EstimatedDistanceKM:     &distKM,
		CreatedAt:               now,
		UpdatedAt:               now,
	}

	if err := s.repo.CreateRequest(ctx, r); err != nil {
		return nil, err
	}

	return &CreateAmbulanceResponse{
		RequestID:     requestID,
		RequestCode:   code,
		Status:        status,
		AssignedFleet: assignedDetails,
	}, nil
}

func (s *ambulanceService) GetRequest(ctx context.Context, id uuid.UUID) (*Request, *AssignedFleetDetails, error) {
	return s.repo.GetRequestByID(ctx, id)
}

func (s *ambulanceService) SubmitDriverLocation(ctx context.Context, driverID uuid.UUID, lat float64, lon float64) error {
	fleet, err := s.repo.GetFleetByDriverID(ctx, driverID)
	if err != nil {
		return err
	}
	return s.repo.InsertTelemetry(ctx, fleet.ID, lat, lon)
}

func (s *ambulanceService) UpdateStatus(ctx context.Context, id uuid.UUID, status string) error {
	return s.repo.UpdateRequestStatus(ctx, id, status)
}
