package booking

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
)

type mockBookingRepo struct {
	services  []ServiceCatalog
	providers []ProviderSummary
	bookings  map[uuid.UUID]*HomeCareBooking
}

func (m *mockBookingRepo) ListServices(ctx context.Context) ([]ServiceCatalog, error) {
	return m.services, nil
}

func (m *mockBookingRepo) ListProviders(ctx context.Context, specialization string) ([]ProviderSummary, error) {
	return m.providers, nil
}

func (m *mockBookingRepo) GetProviderByID(ctx context.Context, providerID uuid.UUID) (*ProviderSummary, error) {
	for _, p := range m.providers {
		if p.ProviderID == providerID {
			return &p, nil
		}
	}
	return nil, ErrProviderNotFound
}

func (m *mockBookingRepo) CreateBooking(ctx context.Context, booking *HomeCareBooking) error {
	m.bookings[booking.ID] = booking
	return nil
}

func (m *mockBookingRepo) GetBookingByID(ctx context.Context, id uuid.UUID) (*HomeCareBooking, error) {
	if b, ok := m.bookings[id]; ok {
		return b, nil
	}
	return nil, ErrBookingNotFound
}

func (m *mockBookingRepo) ListBookingsByPatient(ctx context.Context, patientID uuid.UUID) ([]HomeCareBooking, error) {
	var list []HomeCareBooking
	for _, b := range m.bookings {
		if b.PatientID == patientID {
			list = append(list, *b)
		}
	}
	return list, nil
}

func (m *mockBookingRepo) UpdateBookingStatus(ctx context.Context, id uuid.UUID, status string) error {
	if b, ok := m.bookings[id]; ok {
		b.Status = status
	}
	return nil
}

func TestListServicesAndProviders(t *testing.T) {
	repo := &mockBookingRepo{
		services: []ServiceCatalog{
			{ID: uuid.New(), ServiceName: "Perawatan Luka", BaseRate: 200000},
		},
		providers: []ProviderSummary{
			{ProviderID: uuid.New(), FullName: "Ns. Ratna", HourlyRate: 200000, IsVerified: true},
		},
		bookings: make(map[uuid.UUID]*HomeCareBooking),
	}

	svc := NewService(repo, nil)

	services, err := svc.ListServices(context.Background())
	if err != nil || len(services) != 1 {
		t.Fatalf("expected 1 service, got %d", len(services))
	}

	providers, err := svc.ListProviders(context.Background(), "")
	if err != nil || len(providers) != 1 {
		t.Fatalf("expected 1 provider, got %d", len(providers))
	}
}

func TestTimeRangeValidation(t *testing.T) {
	repo := &mockBookingRepo{
		bookings: make(map[uuid.UUID]*HomeCareBooking),
	}
	svc := NewService(repo, nil)

	now := time.Now()
	req := &CreateBookingRequest{
		HealthcareProviderID: uuid.New(),
		StartTime:            now,
		EndTime:              now.Add(-1 * time.Hour),
	}

	_, err := svc.CreateBooking(context.Background(), uuid.New(), req)
	if err != ErrInvalidTimeRange {
		t.Fatalf("expected ErrInvalidTimeRange, got %v", err)
	}
}
