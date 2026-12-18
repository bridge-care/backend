package consultation

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

type Consultation struct {
	ID                 uuid.UUID       `json:"id"`
	ConsultationCode   string          `json:"consultation_code"`
	PatientID          uuid.UUID       `json:"patient_id"`
	DoctorID           uuid.UUID       `json:"doctor_id"`
	ScheduledStart     *time.Time      `json:"scheduled_start,omitempty"`
	ActualStartedAt    *time.Time      `json:"actual_started_at,omitempty"`
	ActualEndedAt      *time.Time      `json:"actual_ended_at,omitempty"`
	MaxDurationSeconds int             `json:"max_duration_seconds"`
	Price              decimal.Decimal `json:"price"`
	Status             string          `json:"status"`
	MedicalSummary     *string         `json:"medical_summary,omitempty"`
	PrescriptionData   any             `json:"prescription_data,omitempty"`
	CreatedAt          time.Time       `json:"created_at"`
	UpdatedAt          time.Time       `json:"updated_at"`
}

type Message struct {
	ID             uuid.UUID `json:"id"`
	ConsultationID uuid.UUID `json:"consultation_id"`
	SenderID       uuid.UUID `json:"sender_id"`
	MessageType    string    `json:"message_type"`
	Content        string    `json:"content"`
	Payload        any       `json:"payload,omitempty"`
	SentAt         time.Time `json:"sent_at"`
}

type CreateConsultationRequest struct {
	DoctorID       uuid.UUID  `json:"doctor_id"`
	ScheduledStart *time.Time `json:"scheduled_start,omitempty"`
}

type ConsultationPaymentDetails struct {
	OrderID     string `json:"order_id"`
	SnapToken   string `json:"snap_token"`
	RedirectURL string `json:"redirect_url"`
}

type CreateConsultationResponse struct {
	ConsultationID   uuid.UUID                  `json:"consultation_id"`
	ConsultationCode string                     `json:"consultation_code"`
	Status           string                     `json:"status"`
	Price            decimal.Decimal            `json:"price"`
	PaymentDetails   ConsultationPaymentDetails `json:"payment_details"`
}

type WSTicketResponse struct {
	Ticket           string `json:"ticket"`
	WSEndpoint       string `json:"ws_endpoint"`
	ExpiresInSeconds int    `json:"expires_in_seconds"`
}

type FileSummaryRequest struct {
	MedicalSummary   string `json:"medical_summary"`
	PrescriptionData any    `json:"prescription_data"`
}

type WSMessage struct {
	Event string `json:"event"`
	Data  any    `json:"data"`
}

type ICEServerConfig struct {
	URLs       []string `json:"urls"`
	Username   string   `json:"username,omitempty"`
	Credential string   `json:"credential,omitempty"`
}
