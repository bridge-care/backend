package booking

import (
	"errors"

	"github.com/shopspring/decimal"
)

type UpsertServiceRequest struct {
	ServiceName string          `json:"service_name"`
	Category    string          `json:"category"`
	Description string          `json:"description"`
	BaseRate    decimal.Decimal `json:"base_rate"`
	IsActive    *bool           `json:"is_active"`
}

var ErrServiceConflict = errors.New("service catalog name already exists")
var errAdminServiceNotFound = errors.New("service catalog not found")

var errAdminValidation = errors.New("validation failed")
