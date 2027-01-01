package ambulance

import (
	"errors"
	"time"

	"github.com/google/uuid"
)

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

var ErrFleetConflict = errors.New("ambulance fleet plate or driver already assigned")
var ErrFleetBusy = errors.New("cannot deactivate or reassign active ambulance fleet")
var ErrDriverInvalid = errors.New("driver_id must belong to an active AMBULANCE_DRIVER")

var errAdminValidation = errors.New("validation failed")
