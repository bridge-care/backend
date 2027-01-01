package payment

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

var ErrSnapUnavailable = errors.New("payment gateway is temporarily unavailable")
var ErrValidation = errors.New("invalid payment request payload")
var ErrOrderNotBillable = fmt.Errorf("%w: order cannot be billed", ErrSnapUnavailable)

const SnapTimeout = 20 * time.Second
const GRPCTokenHeader = "authorization"
const GRPCMessageLimit = 8 << 10

type Initiator interface {
	CreateSnapTransaction(context.Context, *CreateSnapTokenRequest) (*CreateSnapTokenResponse, error)
}

type CreateSnapTokenRequest struct {
	SnapStartsAt       time.Time       `json:"-"`
	PatientID          uuid.UUID       `json:"-"`
	OrderID            string          `json:"order_id"`
	BookingID          *uuid.UUID      `json:"booking_id,omitempty"`
	ConsultationID     *uuid.UUID      `json:"consultation_id,omitempty"`
	AmbulanceRequestID *uuid.UUID      `json:"ambulance_request_id,omitempty"`
	GrossAmount        decimal.Decimal `json:"gross_amount"`
	Customer           struct {
		FullName string `json:"full_name"`
		Email    string `json:"email"`
		Phone    string `json:"phone"`
	} `json:"customer"`
}

type CreateSnapTokenResponse struct {
	OrderID     string `json:"order_id"`
	Token       string `json:"token"`
	RedirectURL string `json:"redirect_url"`
}
