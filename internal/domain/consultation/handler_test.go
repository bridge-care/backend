package consultation

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/platform/middleware"
)

type mockBroker struct{}

func (m *mockBroker) Publish(ctx context.Context, channel string, senderID uuid.UUID, event string, payload any) error {
	return nil
}

func (m *mockBroker) Subscribe(ctx context.Context, channel string) *redis.PubSub {
	return nil
}

type mockConsultationService struct {
	consultation *Consultation
}

func (m *mockConsultationService) CreateConsultation(ctx context.Context, patientID uuid.UUID, req *CreateConsultationRequest) (*CreateConsultationResponse, error) {
	return &CreateConsultationResponse{
		ConsultationID:   uuid.New(),
		ConsultationCode: "TC-001",
		Status:           "PENDING_PAYMENT",
		Price:            decimal.NewFromInt(150000),
	}, nil
}

func (m *mockConsultationService) GetConsultation(ctx context.Context, id uuid.UUID) (*Consultation, error) {
	return m.consultation, nil
}

func (m *mockConsultationService) GenerateWSTicket(ctx context.Context, userID uuid.UUID, consultationID uuid.UUID) (*WSTicketResponse, error) {
	return m.GenerateWSTicketWithRole(ctx, userID, "PATIENT", consultationID)
}

func (m *mockConsultationService) GenerateWSTicketWithRole(ctx context.Context, userID uuid.UUID, role string, consultationID uuid.UUID) (*WSTicketResponse, error) {
	return &WSTicketResponse{
		Ticket:           "valid-ticket-token",
		WSEndpoint:       "/ws/consultations",
		ExpiresInSeconds: 30,
	}, nil
}

func (m *mockConsultationService) ValidateAndConsumeWSTicket(ctx context.Context, token string) (uuid.UUID, uuid.UUID, error) {
	return uuid.New(), uuid.New(), nil
}

func (m *mockConsultationService) ValidateAndConsumeWSTicketWithRole(ctx context.Context, token string) (uuid.UUID, uuid.UUID, string, error) {
	return uuid.New(), uuid.New(), "PATIENT", nil
}

func (m *mockConsultationService) EngageSession(ctx context.Context, id uuid.UUID) error {
	return nil
}

func (m *mockConsultationService) GetICEServers(ctx context.Context) ([]ICEServerConfig, error) {
	return []ICEServerConfig{
		{
			URLs: []string{"stun:stun.l.google.com:19302"},
		},
	}, nil
}

func (m *mockConsultationService) ListUserConsultations(ctx context.Context, userID uuid.UUID, role string) ([]Consultation, error) {
	return []Consultation{*m.consultation}, nil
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
	hub := NewHub(svc, &mockBroker{})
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

	iceReq := httptest.NewRequest(http.MethodGet, "/api/v1/consultations/ice-servers", nil)
	iceRec := httptest.NewRecorder()
	h.GetICEServers(iceRec, iceReq)
	if iceRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for ice servers, got %d", iceRec.Code)
	}

	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/consultations", nil)
	listReq = listReq.WithContext(context.WithValue(listReq.Context(), middleware.UserContextKey, claims))
	listRec := httptest.NewRecorder()
	h.ListConsultations(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for list consultations, got %d", listRec.Code)
	}
}
