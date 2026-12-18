package booking

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/platform/middleware"
)

type mockBookingService struct {
	services  []ServiceCatalog
	providers []ProviderSummary
	booking   *HomeCareBooking
}

func (m *mockBookingService) ListServices(ctx context.Context) ([]ServiceCatalog, error) {
	return m.services, nil
}

func (m *mockBookingService) ListProviders(ctx context.Context, specialization string) ([]ProviderSummary, error) {
	return m.providers, nil
}

func (m *mockBookingService) CreateBooking(ctx context.Context, patientID uuid.UUID, req *CreateBookingRequest) (*CreateBookingResponse, error) {
	return &CreateBookingResponse{
		BookingID:   uuid.New(),
		BookingCode: "HC-20261010-001",
		Status:      "PENDING_PAYMENT",
		TotalPrice:  decimal.NewFromInt(200000),
	}, nil
}

func (m *mockBookingService) GetBooking(ctx context.Context, id uuid.UUID) (*HomeCareBooking, error) {
	if m.booking != nil {
		return m.booking, nil
	}
	return nil, ErrBookingNotFound
}

func (m *mockBookingService) ListMyBookings(ctx context.Context, patientID uuid.UUID) ([]HomeCareBooking, error) {
	if m.booking != nil {
		return []HomeCareBooking{*m.booking}, nil
	}
	return []HomeCareBooking{}, nil
}

func TestBookingHandler(t *testing.T) {
	bID := uuid.New()
	pID := uuid.New()
	svc := &mockBookingService{
		services: []ServiceCatalog{
			{ID: uuid.New(), ServiceName: "Perawatan Luka", BaseRate: decimal.NewFromInt(150000)},
		},
		providers: []ProviderSummary{
			{ProviderID: pID, FullName: "Ns. Ratna", HourlyRate: decimal.NewFromInt(200000)},
		},
		booking: &HomeCareBooking{
			ID:          bID,
			BookingCode: "HC-001",
			PatientID:   pID,
			Status:      "PENDING_PAYMENT",
		},
	}
	h := NewHandler(svc)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/services", nil)
	rec := httptest.NewRecorder()
	h.ListServices(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/providers", nil)
	rec = httptest.NewRecorder()
	h.ListProviders(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	body, _ := json.Marshal(CreateBookingRequest{
		HealthcareProviderID: pID,
		StartTime:            time.Now(),
		EndTime:              time.Now().Add(2 * time.Hour),
		ServiceAddress:       "Jakarta",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/bookings", bytes.NewReader(body))
	claims := &middleware.UserClaims{UserID: pID.String(), Role: "PATIENT"}
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserContextKey, claims))
	rec = httptest.NewRecorder()
	h.CreateBooking(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/bookings", nil)
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserContextKey, claims))
	rec = httptest.NewRecorder()
	h.ListMyBookings(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
}
