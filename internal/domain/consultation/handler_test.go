package consultation

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/middleware"
)

type mockConsultationService struct {
	consultation *Consultation
}

func (m *mockConsultationService) CreateConsultation(ctx context.Context, patientID uuid.UUID, req *CreateConsultationRequest) (*CreateConsultationResponse, error) {
	return &CreateConsultationResponse{
		ConsultationID:   uuid.New(),
		ConsultationCode: "TC-001",
		Status:           "PENDING_PAYMENT",
		Price:            150000,
	}, nil
}

func (m *mockConsultationService) GetConsultation(ctx context.Context, id uuid.UUID) (*Consultation, error) {
	return m.consultation, nil
}

func (m *mockConsultationService) GenerateWSTicket(ctx context.Context, userID uuid.UUID, consultationID uuid.UUID) (*WSTicketResponse, error) {
	return &WSTicketResponse{
		Ticket:           "valid-ticket-token",
		WSEndpoint:       "/ws/consultations",
		ExpiresInSeconds: 30,
	}, nil
}

func (m *mockConsultationService) ValidateAndConsumeWSTicket(ctx context.Context, token string) (uuid.UUID, uuid.UUID, error) {
	return uuid.New(), uuid.New(), nil
}

func (m *mockConsultationService) SaveMessage(ctx context.Context, msg *Message) error {
	return nil
}

func (m *mockConsultationService) ListMessages(ctx context.Context, consultationID uuid.UUID, limit int) ([]Message, error) {
	return []Message{}, nil
}

func (m *mockConsultationService) FileSummary(ctx context.Context, id uuid.UUID, summary string, prescriptionData any) error {
	return nil
}

func TestConsultationHandler(t *testing.T) {
	cID := uuid.New()
	pID := uuid.New()
	dID := uuid.New()
	svc := &mockConsultationService{
		consultation: &Consultation{
			ID:               cID,
			ConsultationCode: "TC-001",
			PatientID:        pID,
			DoctorID:         dID,
			Status:           "PENDING_PAYMENT",
		},
	}
	hub := NewHub(svc)
	h := NewHandler(svc, hub)

	body, _ := json.Marshal(CreateConsultationRequest{DoctorID: dID})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/consultations", bytes.NewReader(body))
	claims := &middleware.UserClaims{UserID: pID.String(), Role: "PATIENT"}
	req = req.WithContext(context.WithValue(req.Context(), middleware.UserContextKey, claims))
	rec := httptest.NewRecorder()
	h.CreateConsultation(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d", rec.Code)
	}
}
