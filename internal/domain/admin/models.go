package admin

import (
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

var (
	ErrProviderNotFound  = errors.New("healthcare provider not found")
	ErrServiceNotFound   = errors.New("service catalog not found")
	ErrServiceConflict   = errors.New("service catalog name already exists")
	ErrFleetNotFound     = errors.New("ambulance fleet not found")
	ErrFleetConflict     = errors.New("ambulance fleet plate or driver already assigned")
	ErrFleetBusy         = errors.New("cannot deactivate or reassign active ambulance fleet")
	ErrDriverInvalid     = errors.New("driver_id must belong to an active AMBULANCE_DRIVER")
	ErrRefundNotFound    = errors.New("payment order not found")
	ErrRefundNotEligible = errors.New("order is not in REQUIRES_REFUND status")
	ErrInvalidCursor     = errors.New("invalid pagination cursor")
	ErrValidation        = errors.New("validation failed")
)

type Actor struct {
	UserID    uuid.UUID
	Name      string
	Role      string
	IPAddress string
	UserAgent string
}

type ProviderItem struct {
	ID                 uuid.UUID       `json:"id"`
	UserID             uuid.UUID       `json:"user_id"`
	FullName           string          `json:"full_name"`
	Email              string          `json:"email"`
	PhoneNumber        string          `json:"phone_number"`
	Role               string          `json:"role"`
	STRNumber          string          `json:"str_number"`
	SIPNumber          *string         `json:"sip_number,omitempty"`
	STRDocumentURL     *string         `json:"str_document_url,omitempty"`
	SIPDocumentURL     *string         `json:"sip_document_url,omitempty"`
	Specialization     string          `json:"specialization"`
	HourlyRate         decimal.Decimal `json:"hourly_rate"`
	Bio                *string         `json:"bio,omitempty"`
	Rating             decimal.Decimal `json:"rating"`
	TotalReviews       int             `json:"total_reviews"`
	IsVerified         bool            `json:"is_verified"`
	VerificationStatus string          `json:"verification_status"`
	VerifiedAt         *time.Time      `json:"verified_at,omitempty"`
	RejectionReason    *string         `json:"rejection_reason,omitempty"`
	CreatedAt          time.Time       `json:"created_at"`
}

type ProviderFilter struct {
	VerificationStatus string
	Role               string
	Page               int
	Limit              int
}

type VerifyProviderRequest struct {
	Status          string  `json:"status"`
	RejectionReason *string `json:"rejection_reason"`
}

type ServiceCatalogItem struct {
	ID          uuid.UUID       `json:"id"`
	ServiceName string          `json:"service_name"`
	Category    string          `json:"category"`
	Description string          `json:"description"`
	BaseRate    decimal.Decimal `json:"base_rate"`
	IsActive    bool            `json:"is_active"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

type UpsertServiceRequest struct {
	ServiceName string          `json:"service_name"`
	Category    string          `json:"category"`
	Description string          `json:"description"`
	BaseRate    decimal.Decimal `json:"base_rate"`
	IsActive    *bool           `json:"is_active"`
}

type FleetItem struct {
	ID                    uuid.UUID  `json:"id"`
	VehiclePlateNumber    string     `json:"vehicle_plate_number"`
	ModelName             string     `json:"model_name"`
	DriverID              uuid.UUID  `json:"driver_id"`
	DriverName            string     `json:"driver_name"`
	OperationalStatus     string     `json:"operational_status"`
	IsActive              bool       `json:"is_active"`
	Latitude              *float64   `json:"latitude,omitempty"`
	Longitude             *float64   `json:"longitude,omitempty"`
	LastLocationUpdatedAt *time.Time `json:"last_location_updated_at,omitempty"`
}

type CreateFleetRequest struct {
	VehiclePlateNumber string   `json:"vehicle_plate_number"`
	ModelName          string   `json:"model_name"`
	DriverID           string   `json:"driver_id"`
	OperationalStatus  string   `json:"operational_status"`
	Latitude           *float64 `json:"latitude"`
	Longitude          *float64 `json:"longitude"`
}

type UpdateFleetRequest struct {
	VehiclePlateNumber *string `json:"vehicle_plate_number"`
	ModelName          *string `json:"model_name"`
	DriverID           *string `json:"driver_id"`
	OperationalStatus  *string `json:"operational_status"`
	IsActive           *bool   `json:"is_active"`
}

type LedgerEntryItem struct {
	ID           uuid.UUID       `json:"id"`
	PaymentID    *uuid.UUID      `json:"payment_id,omitempty"`
	OrderID      string          `json:"order_id"`
	EntryType    string          `json:"entry_type"`
	Amount       decimal.Decimal `json:"amount"`
	BalanceAfter decimal.Decimal `json:"balance_after"`
	ReasonCode   string          `json:"reason_code"`
	Description  *string         `json:"description,omitempty"`
	CreatedAt    time.Time       `json:"created_at"`
}

type LedgerFilter struct {
	OrderID   string
	EntryType string
	Cursor    string
	Limit     int
}

type ProcessRefundRequest struct {
	OrderID string `json:"order_id"`
	Reason  string `json:"reason"`
}

type ProcessRefundResponse struct {
	OrderID        string          `json:"order_id"`
	RefundStatus   string          `json:"refund_status"`
	RefundedAmount decimal.Decimal `json:"refunded_amount"`
	ProcessedAt    time.Time       `json:"processed_at"`
}

type OperationalMetrics struct {
	ActiveBookings              int64           `json:"active_bookings"`
	ActiveConsultations         int64           `json:"active_consultations"`
	ActiveAmbulanceRequests     int64           `json:"active_ambulance_requests"`
	PendingProviderVerification int64           `json:"pending_provider_verifications"`
	RequiresRefundCount         int64           `json:"requires_refund_count"`
	AvailableFleets             int64           `json:"available_fleets"`
	DispatchedFleets            int64           `json:"dispatched_fleets"`
	LedgerBalance               decimal.Decimal `json:"ledger_balance"`
}

type AuditLogFilter struct {
	Action     string
	EntityType string
	Cursor     string
	Limit      int
}
