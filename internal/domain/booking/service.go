package booking

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

var (
	ErrSlotAlreadyLocked = errors.New("the selected provider time slot is currently being held or has been booked")
	ErrInvalidTimeRange  = errors.New("end time must be after start time")
)

type Service interface {
	ListServices(ctx context.Context) ([]ServiceCatalog, error)
	ListProviders(ctx context.Context, specialization string) ([]ProviderSummary, error)
	CreateBooking(ctx context.Context, patientID uuid.UUID, req *CreateBookingRequest) (*CreateBookingResponse, error)
	GetBooking(ctx context.Context, id uuid.UUID) (*HomeCareBooking, error)
	ListMyBookings(ctx context.Context, patientID uuid.UUID) ([]HomeCareBooking, error)
}

type bookingService struct {
	repo  Repository
	redis *redis.Client
}

func NewService(repo Repository, redisClient *redis.Client) Service {
	return &bookingService{
		repo:  repo,
		redis: redisClient,
	}
}

func (s *bookingService) ListServices(ctx context.Context) ([]ServiceCatalog, error) {
	return s.repo.ListServices(ctx)
}

func (s *bookingService) ListProviders(ctx context.Context, specialization string) ([]ProviderSummary, error) {
	return s.repo.ListProviders(ctx, specialization)
}

func (s *bookingService) CreateBooking(ctx context.Context, patientID uuid.UUID, req *CreateBookingRequest) (*CreateBookingResponse, error) {
	if !req.EndTime.After(req.StartTime) {
		return nil, ErrInvalidTimeRange
	}

	provider, err := s.repo.GetProviderByID(ctx, req.HealthcareProviderID)
	if err != nil {
		return nil, err
	}

	lockKey := fmt.Sprintf("lock:provider:%s:%d:%d", req.HealthcareProviderID, req.StartTime.Unix(), req.EndTime.Unix())
	acquired, err := s.redis.SetNX(ctx, lockKey, patientID.String(), 15*time.Minute).Result()
	if err != nil {
		return nil, fmt.Errorf("redis lock check error: %w", err)
	}
	if !acquired {
		return nil, ErrSlotAlreadyLocked
	}

	durationHours := math.Ceil(req.EndTime.Sub(req.StartTime).Hours())
	if durationHours < 1 {
		durationHours = 1
	}
	totalPrice := provider.HourlyRate * durationHours

	now := time.Now()
	bookingID := uuid.New()
	bookingCode := fmt.Sprintf("HC-%s-%s", now.Format("20060102"), bookingID.String()[:8])
	orderID := fmt.Sprintf("ORDER-%s", bookingCode)

	b := &HomeCareBooking{
		ID:                   bookingID,
		BookingCode:          bookingCode,
		PatientID:            patientID,
		HealthcareProviderID: req.HealthcareProviderID,
		ServiceID:            req.ServiceID,
		StartTime:            req.StartTime,
		EndTime:              req.EndTime,
		ServiceAddress:       req.ServiceAddress,
		ServiceLatitude:      req.ServiceLatitude,
		ServiceLongitude:     req.ServiceLongitude,
		BasePrice:            provider.HourlyRate,
		TotalPrice:           totalPrice,
		Status:               "PENDING_PAYMENT",
		CreatedAt:            now,
		UpdatedAt:            now,
	}

	if err := s.repo.CreateBooking(ctx, b); err != nil {
		s.redis.Del(ctx, lockKey)
		return nil, err
	}

	lockExpiresAt := now.Add(15 * time.Minute)

	return &CreateBookingResponse{
		BookingID:     bookingID,
		BookingCode:   bookingCode,
		Status:        "PENDING_PAYMENT",
		TotalPrice:    totalPrice,
		LockExpiresAt: lockExpiresAt,
		PaymentDetails: BookingPaymentDetails{
			OrderID:     orderID,
			SnapToken:   "snap-token-" + bookingID.String()[:8],
			RedirectURL: "https://app.sandbox.midtrans.com/snap/v2/vtweb/" + bookingID.String()[:8],
		},
	}, nil
}

func (s *bookingService) GetBooking(ctx context.Context, id uuid.UUID) (*HomeCareBooking, error) {
	return s.repo.GetBookingByID(ctx, id)
}

func (s *bookingService) ListMyBookings(ctx context.Context, patientID uuid.UUID) ([]HomeCareBooking, error) {
	return s.repo.ListBookingsByPatient(ctx, patientID)
}
