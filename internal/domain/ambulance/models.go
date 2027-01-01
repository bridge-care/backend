package ambulance

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

type Fleet struct {
	ID                    uuid.UUID  `json:"id"`
	VehiclePlateNumber    string     `json:"vehicle_plate_number"`
	ModelName             string     `json:"model_name"`
	DriverID              uuid.UUID  `json:"driver_id"`
	OperationalStatus     string     `json:"operational_status"`
	IsActive              bool       `json:"is_active"`
	Latitude              *float64   `json:"latitude,omitempty"`
	Longitude             *float64   `json:"longitude,omitempty"`
	LastLocationUpdatedAt *time.Time `json:"last_location_updated_at,omitempty"`
	CreatedAt             time.Time  `json:"created_at"`
	UpdatedAt             time.Time  `json:"updated_at"`
}

type FleetStatusItem struct {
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

type Request struct {
	ID                      uuid.UUID       `json:"id"`
	RequestCode             string          `json:"request_code"`
	PatientID               uuid.UUID       `json:"patient_id"`
	AssignedFleetID         *uuid.UUID      `json:"assigned_fleet_id,omitempty"`
	PickupAddress           string          `json:"pickup_address"`
	PickupLatitude          float64         `json:"pickup_latitude"`
	PickupLongitude         float64         `json:"pickup_longitude"`
	DestinationHospitalName *string         `json:"destination_hospital_name,omitempty"`
	DestinationLatitude     *float64        `json:"destination_latitude,omitempty"`
	DestinationLongitude    *float64        `json:"destination_longitude,omitempty"`
	Status                  string          `json:"status"`
	EstimatedDistanceKM     *float64        `json:"estimated_distance_km,omitempty"`
	TotalFare               decimal.Decimal `json:"total_fare"`
	CreatedAt               time.Time       `json:"created_at"`
	UpdatedAt               time.Time       `json:"updated_at"`
}

type CreateAmbulanceRequest struct {
	PickupAddress           string   `json:"pickup_address"`
	PickupLatitude          float64  `json:"pickup_latitude"`
	PickupLongitude         float64  `json:"pickup_longitude"`
	DestinationHospitalName string   `json:"destination_hospital_name,omitempty"`
	DestinationLatitude     *float64 `json:"destination_latitude,omitempty"`
	DestinationLongitude    *float64 `json:"destination_longitude,omitempty"`
}

type AssignedFleetDetails struct {
	FleetID                 uuid.UUID `json:"fleet_id"`
	VehiclePlateNumber      string    `json:"vehicle_plate_number"`
	DriverName              string    `json:"driver_name"`
	DriverPhone             string    `json:"driver_phone"`
	CurrentLatitude         float64   `json:"current_latitude"`
	CurrentLongitude        float64   `json:"current_longitude"`
	EstimatedArrivalMinutes int       `json:"estimated_arrival_minutes"`
}

type CreateAmbulanceResponse struct {
	RequestID     uuid.UUID             `json:"request_id"`
	RequestCode   string                `json:"request_code"`
	Status        string                `json:"status"`
	AssignedFleet *AssignedFleetDetails `json:"assigned_fleet,omitempty"`
}

type DriverLocationRequest struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

type UpdateStatusRequest struct {
	Status string `json:"status"`
}

type PostServicePayment struct {
	OrderID     string          `json:"order_id"`
	GrossAmount decimal.Decimal `json:"gross_amount"`
	SnapToken   string          `json:"snap_token"`
	RedirectURL string          `json:"redirect_url"`
}

type UpdateStatusResponse struct {
	RequestID      uuid.UUID           `json:"request_id"`
	PreviousStatus string              `json:"previous_status"`
	CurrentStatus  string              `json:"current_status"`
	TotalFare      decimal.Decimal     `json:"total_fare"`
	PaymentDetails *PostServicePayment `json:"payment_details,omitempty"`
}

type AmbulanceWSTicketRequest struct {
	RequestID *uuid.UUID `json:"request_id,omitempty"`
}

type AmbulanceWSTicketResponse struct {
	Ticket           string `json:"ticket"`
	WSEndpoint       string `json:"ws_endpoint"`
	ExpiresInSeconds int    `json:"expires_in_seconds"`
	Scope            string `json:"scope"`
}

type LocationBroadcast struct {
	RequestID               *uuid.UUID `json:"request_id,omitempty"`
	FleetID                 uuid.UUID  `json:"fleet_id"`
	Latitude                float64    `json:"latitude"`
	Longitude               float64    `json:"longitude"`
	EstimatedArrivalMinutes *int       `json:"estimated_arrival_minutes,omitempty"`
	Status                  string     `json:"status"`
	RecordedAt              time.Time  `json:"recorded_at"`
}

type CoverageArea struct {
	ID        uuid.UUID
	AreaCode  string
	AreaName  string
	BaseFare  decimal.Decimal
	PerKMFare decimal.Decimal
}

type TelemetryPoint struct {
	Latitude   float64
	Longitude  float64
	RecordedAt time.Time
}

type RequestListFilter struct {
	PatientID *uuid.UUID
	DriverID  *uuid.UUID
	Status    string
	Page      int
	Limit     int
}

type CustomerContact struct {
	FullName string
	Email    string
	Phone    string
}

type TransitionResult struct {
	RequestID      uuid.UUID
	RequestCode    string
	PatientID      uuid.UUID
	FleetID        *uuid.UUID
	PreviousStatus string
	CurrentStatus  string
	TotalFare      decimal.Decimal
	contact        *CustomerContact
}
