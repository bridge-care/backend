package payment

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

type Payment struct {
	ID                 uuid.UUID       `json:"id"`
	OrderID            string          `json:"order_id"`
	BookingID          *uuid.UUID      `json:"booking_id,omitempty"`
	ConsultationID     *uuid.UUID      `json:"consultation_id,omitempty"`
	AmbulanceRequestID *uuid.UUID      `json:"ambulance_request_id,omitempty"`
	GrossAmount        decimal.Decimal `json:"gross_amount"`
	Currency           string          `json:"currency"`
	PaymentType        *string         `json:"payment_type,omitempty"`
	TransactionStatus  string          `json:"transaction_status"`
	PaymentToken       *string         `json:"payment_token,omitempty"`
	RedirectURL        *string         `json:"redirect_url,omitempty"`
	SettlementTime     *time.Time      `json:"settlement_time,omitempty"`
	ExpiryTime         time.Time       `json:"expiry_time"`
	CreatedAt          time.Time       `json:"created_at"`
	UpdatedAt          time.Time       `json:"updated_at"`
}

type PaymentOwnerInfo struct {
	Payment
	PatientID    uuid.UUID `json:"patient_id"`
	ServiceType  string    `json:"service_type"`
	TargetStatus string    `json:"target_status"`
}

type PaymentListFilter struct {
	PatientID   *uuid.UUID
	Status      string
	ServiceType string
	Page        int
	Limit       int
}

type MidtransWebhookPayload struct {
	OrderID           string `json:"order_id"`
	TransactionID     string `json:"transaction_id"`
	GrossAmount       string `json:"gross_amount"`
	Currency          string `json:"currency"`
	PaymentType       string `json:"payment_type"`
	TransactionTime   string `json:"transaction_time"`
	TransactionStatus string `json:"transaction_status"`
	FraudStatus       string `json:"fraud_status,omitempty"`
	StatusCode        string `json:"status_code"`
	SignatureKey      string `json:"signature_key"`
}

type WebhookProcessingResult struct {
	OrderID string `json:"order_id"`
	Action  string `json:"action"`
	Status  string `json:"status"`
	Reason  string `json:"reason,omitempty"`
}

type CreateSnapTokenRequest struct {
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
