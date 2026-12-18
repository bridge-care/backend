package booking

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"
)

type mockBookingRepo struct {
	services  []ServiceCatalog
	providers []ProviderSummary
	bookings  map[uuid.UUID]*HomeCareBooking
	mu        sync.Mutex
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
	m.mu.Lock()
	defer m.mu.Unlock()
	m.bookings[booking.ID] = booking
	return nil
}

func (m *mockBookingRepo) GetBookingByID(ctx context.Context, id uuid.UUID) (*HomeCareBooking, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if b, ok := m.bookings[id]; ok {
		return b, nil
	}
	return nil, ErrBookingNotFound
}

func (m *mockBookingRepo) ListBookingsByPatient(ctx context.Context, patientID uuid.UUID) ([]HomeCareBooking, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var list []HomeCareBooking
	for _, b := range m.bookings {
		if b.PatientID == patientID {
			list = append(list, *b)
		}
	}
	return list, nil
}

func (m *mockBookingRepo) UpdateBookingStatus(ctx context.Context, id uuid.UUID, status string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if b, ok := m.bookings[id]; ok {
		b.Status = status
	}
	return nil
}

func TestListServicesAndProviders(t *testing.T) {
	repo := &mockBookingRepo{
		services: []ServiceCatalog{
			{ID: uuid.New(), ServiceName: "Perawatan Luka", BaseRate: decimal.NewFromInt(200000)},
		},
		providers: []ProviderSummary{
			{ProviderID: uuid.New(), FullName: "Ns. Ratna", HourlyRate: decimal.NewFromInt(200000), IsVerified: true},
		},
		bookings: make(map[uuid.UUID]*HomeCareBooking),
	}

	svc := NewService(repo, nil, nil)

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
	svc := NewService(repo, nil, nil)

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

func TestConcurrentBookingSlotLock(t *testing.T) {
	redisURL := os.Getenv("REDIS_URL")
	if redisURL == "" {
		redisURL = "redis://redis:6379/0"
	}
	opt, err := redis.ParseURL(redisURL)
	if err != nil {
		t.Skip("skipping redis concurrency test: invalid redis url")
	}
	rdb := redis.NewClient(opt)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := rdb.Ping(ctx).Err(); err != nil {
		t.Skip("skipping redis concurrency test: redis not reachable")
	}
	defer func() { _ = rdb.Close() }()

	providerID := uuid.New()
	slotStart := time.Now().Add(24 * time.Hour).Truncate(time.Hour)
	slotEnd := slotStart.Add(2 * time.Hour)
	slotEpoch := slotStart.Unix()
	lockKey := fmt.Sprintf("lock:slot:%s:%d", providerID, slotEpoch)

	_ = rdb.Del(context.Background(), lockKey)
	defer rdb.Del(context.Background(), lockKey)

	repo := &mockBookingRepo{
		providers: []ProviderSummary{
			{ProviderID: providerID, FullName: "Ns. Ratna", HourlyRate: decimal.NewFromInt(150000), IsVerified: true},
		},
		bookings: make(map[uuid.UUID]*HomeCareBooking),
	}
	svc := NewService(repo, rdb, nil)

	concurrentRequests := 100
	var successCount int64
	var conflictCount int64
	var otherErrCount int64

	var wg sync.WaitGroup
	startSignal := make(chan struct{})

	for i := 0; i < concurrentRequests; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-startSignal

			patientID := uuid.New()
			req := &CreateBookingRequest{
				HealthcareProviderID: providerID,
				StartTime:            slotStart,
				EndTime:              slotEnd,
				ServiceAddress:       "Jl. Sudirman No. 1",
			}

			_, err := svc.CreateBooking(context.Background(), patientID, req)
			if err == nil {
				atomic.AddInt64(&successCount, 1)
			} else if errors.Is(err, ErrSlotAlreadyLocked) || err == ErrSlotAlreadyLocked {
				atomic.AddInt64(&conflictCount, 1)
			} else {
				atomic.AddInt64(&otherErrCount, 1)
			}
		}()
	}

	close(startSignal)
	wg.Wait()

	if successCount != 1 {
		t.Fatalf("expected exactly 1 success, got %d", successCount)
	}
	if conflictCount != int64(concurrentRequests-1) {
		t.Fatalf("expected %d conflicts, got %d", concurrentRequests-1, conflictCount)
	}
	if otherErrCount != 0 {
		t.Fatalf("expected 0 other errors, got %d", otherErrCount)
	}
}
