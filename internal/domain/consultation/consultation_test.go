package consultation

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

type mockConsultationRepo struct {
	consultations map[uuid.UUID]*Consultation
	messages      []Message
}

func (m *mockConsultationRepo) CreateConsultation(ctx context.Context, c *Consultation) error {
	m.consultations[c.ID] = c
	return nil
}

func (m *mockConsultationRepo) GetConsultationByID(ctx context.Context, id uuid.UUID) (*Consultation, error) {
	if c, ok := m.consultations[id]; ok {
		return c, nil
	}
	return nil, ErrConsultationNotFound
}

func (m *mockConsultationRepo) UpdateConsultationStatus(ctx context.Context, id uuid.UUID, status string) error {
	if c, ok := m.consultations[id]; ok {
		c.Status = status
	}
	return nil
}

func (m *mockConsultationRepo) StartConsultationSession(ctx context.Context, id uuid.UUID) error {
	if c, ok := m.consultations[id]; ok {
		now := time.Now()
		c.ActualStartedAt = &now
		c.Status = "ACTIVE"
	}
	return nil
}

func (m *mockConsultationRepo) ListConsultationsByUser(ctx context.Context, userID uuid.UUID, role string) ([]Consultation, error) {
	var list []Consultation
	for _, c := range m.consultations {
		if role == "DOCTOR" && c.DoctorID == userID {
			list = append(list, *c)
		} else if role != "DOCTOR" && c.PatientID == userID {
			list = append(list, *c)
		}
	}
	return list, nil
}

func (m *mockConsultationRepo) SaveMessage(ctx context.Context, msg *Message) error {
	m.messages = append(m.messages, *msg)
	return nil
}

func (m *mockConsultationRepo) ListMessages(ctx context.Context, consultationID uuid.UUID, limit int) ([]Message, error) {
	return m.messages, nil
}

func (m *mockConsultationRepo) FileSummary(ctx context.Context, id uuid.UUID, summary string, prescriptionJSON []byte) error {
	if c, ok := m.consultations[id]; ok {
		c.MedicalSummary = &summary
		c.Status = "SUMMARY_FILED"
	}
	return nil
}

func TestCreateConsultation(t *testing.T) {
	repo := &mockConsultationRepo{
		consultations: make(map[uuid.UUID]*Consultation),
	}
	svc := NewService(repo, nil)

	patientID := uuid.New()
	doctorID := uuid.New()
	req := &CreateConsultationRequest{
		DoctorID: doctorID,
	}

	res, err := svc.CreateConsultation(context.Background(), patientID, req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if res.Status != "PENDING_PAYMENT" {
		t.Fatalf("expected PENDING_PAYMENT, got %s", res.Status)
	}

	if !res.Price.Equal(decimal.NewFromInt(150000)) {
		t.Fatalf("expected price 150000, got %s", res.Price.String())
	}

	c, err := svc.GetConsultation(context.Background(), res.ConsultationID)
	if err != nil {
		t.Fatalf("failed to retrieve consultation: %v", err)
	}
	if c.DoctorID != doctorID || c.PatientID != patientID {
		t.Fatalf("mismatched ids in retrieved consultation")
	}
}

func TestSaveAndListMessages(t *testing.T) {
	repo := &mockConsultationRepo{
		consultations: make(map[uuid.UUID]*Consultation),
	}
	svc := NewService(repo, nil)

	consultationID := uuid.New()
	senderID := uuid.New()

	msg := &Message{
		ID:             uuid.New(),
		ConsultationID: consultationID,
		SenderID:       senderID,
		MessageType:    "TEXT",
		Content:        "Halo dokter",
	}

	if err := svc.SaveMessage(context.Background(), msg); err != nil {
		t.Fatalf("failed to save message: %v", err)
	}

	messages, err := svc.ListMessages(context.Background(), consultationID, 10)
	if err != nil || len(messages) != 1 {
		t.Fatalf("expected 1 message, got %d", len(messages))
	}
}

func TestGetICEServers(t *testing.T) {
	repo := &mockConsultationRepo{
		consultations: make(map[uuid.UUID]*Consultation),
	}
	svc := NewService(repo, nil)

	servers, err := svc.GetICEServers(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(servers) == 0 {
		t.Fatalf("expected non-empty ice servers")
	}
}

func TestListUserConsultations(t *testing.T) {
	patientID := uuid.New()
	doctorID := uuid.New()
	cID := uuid.New()
	repo := &mockConsultationRepo{
		consultations: map[uuid.UUID]*Consultation{
			cID: {
				ID:        cID,
				PatientID: patientID,
				DoctorID:  doctorID,
				Status:    "PAID_WAITING_DOCTOR",
			},
		},
	}
	svc := NewService(repo, nil)

	pList, err := svc.ListUserConsultations(context.Background(), patientID, "PATIENT")
	if err != nil || len(pList) != 1 {
		t.Fatalf("expected 1 consultation for patient, got %d", len(pList))
	}

	dList, err := svc.ListUserConsultations(context.Background(), doctorID, "DOCTOR")
	if err != nil || len(dList) != 1 {
		t.Fatalf("expected 1 consultation for doctor, got %d", len(dList))
	}
}
