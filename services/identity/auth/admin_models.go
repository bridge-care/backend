package auth

import (
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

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

var ErrProviderNotFound = errors.New("healthcare provider not found")

var errAdminValidation = errors.New("validation failed")
