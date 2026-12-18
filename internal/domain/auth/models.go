package auth

import (
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

var (
	ErrUserNotFound               = errors.New("user not found")
	ErrUserAlreadyExists          = errors.New("user with this email, phone, or STR already exists")
	ErrInvalidCredentials         = errors.New("invalid email or password")
	ErrInactiveUser               = errors.New("user account is inactive")
	ErrValidation                 = errors.New("validation failed for request payload")
	ErrAdminRegistrationForbidden = errors.New("admin registration via public endpoint is forbidden")
	ErrInvalidProviderRole        = errors.New("provider role must be DOCTOR, NURSE, or PHYSIOTHERAPIST")
	ErrInvalidToken               = errors.New("invalid or expired token")
)

type User struct {
	ID           uuid.UUID  `json:"id"`
	Email        string     `json:"email"`
	PasswordHash string     `json:"-"`
	FullName     string     `json:"full_name"`
	PhoneNumber  string     `json:"phone_number"`
	Role         string     `json:"role"`
	IsActive     bool       `json:"is_active"`
	ProviderID   *uuid.UUID `json:"provider_id,omitempty"`
	IsVerified   bool       `json:"is_verified"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

type PatientProfile struct {
	DateOfBirth           *string `json:"date_of_birth,omitempty"`
	Gender                *string `json:"gender,omitempty"`
	AddressLine           *string `json:"address_line,omitempty"`
	EmergencyContactName  *string `json:"emergency_contact_name,omitempty"`
	EmergencyContactPhone *string `json:"emergency_contact_phone,omitempty"`
	MedicalNotes          *string `json:"medical_notes,omitempty"`
	BloodType             *string `json:"blood_type,omitempty"`
	Allergies             *string `json:"allergies,omitempty"`
	ChronicConditions     *string `json:"chronic_conditions,omitempty"`
}

type ProviderProfile struct {
	ID                 uuid.UUID       `json:"id"`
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
}

type MeResponse struct {
	ID          uuid.UUID        `json:"id"`
	Email       string           `json:"email"`
	FullName    string           `json:"full_name"`
	PhoneNumber string           `json:"phone_number"`
	Role        string           `json:"role"`
	IsActive    bool             `json:"is_active"`
	CreatedAt   time.Time        `json:"created_at"`
	UpdatedAt   time.Time        `json:"updated_at"`
	Profile     *PatientProfile  `json:"profile,omitempty"`
	Provider    *ProviderProfile `json:"provider,omitempty"`
}

type RegisterPatientRequest struct {
	Email                 string  `json:"email"`
	Password              string  `json:"password"`
	FullName              string  `json:"full_name"`
	PhoneNumber           string  `json:"phone_number"`
	DateOfBirth           *string `json:"date_of_birth"`
	Gender                *string `json:"gender"`
	AddressLine           *string `json:"address_line"`
	Address               *string `json:"address"`
	EmergencyContactName  *string `json:"emergency_contact_name"`
	EmergencyContactPhone *string `json:"emergency_contact_phone"`
	MedicalNotes          *string `json:"medical_notes"`
	BloodType             *string `json:"blood_type"`
	Allergies             *string `json:"allergies"`
	ChronicConditions     *string `json:"chronic_conditions"`
}

type RegisterProviderRequest struct {
	Email          string          `json:"email"`
	Password       string          `json:"password"`
	FullName       string          `json:"full_name"`
	PhoneNumber    string          `json:"phone_number"`
	Role           string          `json:"role"`
	STRNumber      string          `json:"str_number"`
	SIPNumber      string          `json:"sip_number"`
	Specialization string          `json:"specialization"`
	HourlyRate     decimal.Decimal `json:"hourly_rate"`
	STRDocumentURL *string         `json:"str_document_url"`
	SIPDocumentURL *string         `json:"sip_document_url"`
	Bio            *string         `json:"bio"`
	Gender         *string         `json:"gender"`
	DateOfBirth    *string         `json:"date_of_birth"`
}

type RegisterResponse struct {
	UserID     uuid.UUID  `json:"user_id"`
	ProviderID *uuid.UUID `json:"provider_id,omitempty"`
	Email      string     `json:"email"`
	FullName   string     `json:"full_name"`
	Role       string     `json:"role"`
	CreatedAt  time.Time  `json:"created_at"`
}

type UpdateProfileRequest struct {
	FullName              *string          `json:"full_name"`
	PhoneNumber           *string          `json:"phone_number"`
	DateOfBirth           *string          `json:"date_of_birth"`
	Gender                *string          `json:"gender"`
	AddressLine           *string          `json:"address_line"`
	Address               *string          `json:"address"`
	EmergencyContactName  *string          `json:"emergency_contact_name"`
	EmergencyContactPhone *string          `json:"emergency_contact_phone"`
	MedicalNotes          *string          `json:"medical_notes"`
	BloodType             *string          `json:"blood_type"`
	Allergies             *string          `json:"allergies"`
	ChronicConditions     *string          `json:"chronic_conditions"`
	Specialization        *string          `json:"specialization"`
	HourlyRate            *decimal.Decimal `json:"hourly_rate"`
	Bio                   *string          `json:"bio"`
	STRDocumentURL        *string          `json:"str_document_url"`
	SIPDocumentURL        *string          `json:"sip_document_url"`
}

type LoginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type UserSummary struct {
	ID         uuid.UUID  `json:"id"`
	ProviderID *uuid.UUID `json:"provider_id,omitempty"`
	Email      string     `json:"email"`
	FullName   string     `json:"full_name"`
	Role       string     `json:"role"`
	IsVerified bool       `json:"is_verified"`
}

type LoginResponse struct {
	AccessToken string      `json:"access_token"`
	TokenType   string      `json:"token_type"`
	ExpiresIn   int         `json:"expires_in"`
	User        UserSummary `json:"user"`
}

type RefreshResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int    `json:"expires_in"`
}
