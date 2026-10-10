package ambulance

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/middleware"
)

type mockAmbulanceService struct {
	reqID uuid.UUID
}

func (m *mockAmbulanceService) CreateRequest(ctx context.Context, patientID uuid.UUID, req *CreateAmbulanceRequest) (*CreateAmbulanceResponse, error) {
	return &CreateAmbulanceResponse{
		RequestID:   m.reqID,
		RequestCode: "AMB-001",
		Status:      "FLEET_ASSIGNED",
	}, nil
}

func (m *mockAmbulanceService) GetRequest(ctx context.Context, id uuid.UUID) (*Request, *AssignedFleetDetails, error) {
	return &Request{
		ID:          id,
		RequestCode: "AMB-001",
		Status:      "FLEET_ASSIGNED",
	}, nil, nil
}

func (m *mockAmbulanceService) SubmitDriverLocation(ctx context.Context, driverID uuid.UUID, lat float64, lon float64) error {
	return nil
}

func (m *mockAmbulanceService) UpdateStatus(ctx context.Context, id uuid.UUID, status string) error {
	return nil
}

func TestAmbulanceHandler(t *testing.T) {
	reqID := uuid.New()
	pID := uuid.New()
	svc := &mockAmbulanceService{reqID: reqID}
	h := NewHandler(svc)

	body, _ := json.Marshal(CreateAmbulanceRequest{
		PickupAddress:   "Menteng",
		PickupLatitude:  -6.190,
		PickupLongitude: 106.840,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/ambulance/requests", bytes.NewReader(body))
	claims := &middleware.UserClaims{UserID: pID.String(), Role: "PATIENT"}
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserContextKey, claims))
	rec := httptest.NewRecorder()
	h.CreateRequest(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d", rec.Code)
	}

	locBody, _ := json.Marshal(DriverLocationRequest{Latitude: -6.190, Longitude: 106.840})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/ambulance/driver/location", bytes.NewReader(locBody))
	driverClaims := &middleware.UserClaims{UserID: uuid.New().String(), Role: "AMBULANCE_DRIVER"}
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserContextKey, driverClaims))
	rec = httptest.NewRecorder()
	h.SubmitDriverLocation(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
}
