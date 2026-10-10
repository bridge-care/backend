package booking

import (
	"time"

	"github.com/google/uuid"
)

type ServiceCatalog struct {
	ID          uuid.UUID `json:"id"`
	ServiceName string    `json:"service_name"`
	Category    string    `json:"category"`
	Description string    `json:"description"`
	BaseRate    float64   `json:"base_rate"`
	IsActive    bool      `json:"is_active"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type ProviderSummary struct {
	ProviderID     uuid.UUID `json:"provider_id"`
	FullName       string    `json:"full_name"`
	Specialization string    `json:"specialization"`
	STRNumber      string    `json:"str_number"`
	HourlyRate     float64   `json:"hourly_rate"`
	IsVerified     bool      `json:"is_verified"`
}

type HomeCareBooking struct {
	ID                   uuid.UUID  `json:"id"`
	BookingCode          string     `json:"booking_code"`
	PatientID            uuid.UUID  `json:"patient_id"`
	HealthcareProviderID uuid.UUID  `json:"healthcare_provider_id"`
	ServiceID            *uuid.UUID `json:"service_id,omitempty"`
	StartTime            time.Time  `json:"start_time"`
	EndTime              time.Time  `json:"end_time"`
	ServiceAddress       string     `json:"service_address"`
	ServiceLatitude      float64    `json:"service_latitude"`
	ServiceLongitude     float64    `json:"service_longitude"`
	BasePrice            float64    `json:"base_price"`
	TotalPrice           float64    `json:"total_price"`
	Status               string     `json:"status"`
	CreatedAt            time.Time  `json:"created_at"`
	UpdatedAt            time.Time  `json:"updated_at"`
}

type CreateBookingRequest struct {
	HealthcareProviderID uuid.UUID  `json:"healthcare_provider_id"`
	ServiceID            *uuid.UUID `json:"service_id,omitempty"`
	StartTime            time.Time  `json:"start_time"`
	EndTime              time.Time  `json:"end_time"`
	ServiceAddress       string     `json:"service_address"`
	ServiceLatitude      float64    `json:"service_latitude"`
	ServiceLongitude     float64    `json:"service_longitude"`
}

type BookingPaymentDetails struct {
	OrderID     string `json:"order_id"`
	SnapToken   string `json:"snap_token"`
	RedirectURL string `json:"redirect_url"`
}

type CreateBookingResponse struct {
	BookingID      uuid.UUID             `json:"booking_id"`
	BookingCode    string                `json:"booking_code"`
	Status         string                `json:"status"`
	TotalPrice     float64               `json:"total_price"`
	LockExpiresAt  time.Time             `json:"lock_expires_at"`
	PaymentDetails BookingPaymentDetails `json:"payment_details"`
}
