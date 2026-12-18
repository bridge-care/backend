package consultation

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"
)

var (
	ErrInvalidWSTicket = errors.New("invalid or expired websocket ticket")
)

type Service interface {
	CreateConsultation(ctx context.Context, patientID uuid.UUID, req *CreateConsultationRequest) (*CreateConsultationResponse, error)
	GetConsultation(ctx context.Context, id uuid.UUID) (*Consultation, error)
	GenerateWSTicket(ctx context.Context, userID uuid.UUID, consultationID uuid.UUID) (*WSTicketResponse, error)
	GenerateWSTicketWithRole(ctx context.Context, userID uuid.UUID, role string, consultationID uuid.UUID) (*WSTicketResponse, error)
	ValidateAndConsumeWSTicket(ctx context.Context, token string) (uuid.UUID, uuid.UUID, error)
	ValidateAndConsumeWSTicketWithRole(ctx context.Context, token string) (uuid.UUID, uuid.UUID, string, error)
	EngageSession(ctx context.Context, id uuid.UUID) error
	GetICEServers(ctx context.Context) ([]ICEServerConfig, error)
	ListUserConsultations(ctx context.Context, userID uuid.UUID, role string) ([]Consultation, error)
	SaveMessage(ctx context.Context, msg *Message) error
	ListMessages(ctx context.Context, consultationID uuid.UUID, limit int) ([]Message, error)
	FileSummary(ctx context.Context, id uuid.UUID, summary string, prescriptionData any) error
}

type consultationService struct {
	repo  Repository
	redis *redis.Client
}

func NewService(repo Repository, redisClient *redis.Client) Service {
	return &consultationService{
		repo:  repo,
		redis: redisClient,
	}
}

func (s *consultationService) CreateConsultation(ctx context.Context, patientID uuid.UUID, req *CreateConsultationRequest) (*CreateConsultationResponse, error) {
	now := time.Now()
	consultationID := uuid.New()
	code := fmt.Sprintf("TC-%s-%s", now.Format("20060102"), consultationID.String()[:8])
	orderID := fmt.Sprintf("ORDER-%s", code)

	price := decimal.NewFromInt(150000)
	c := &Consultation{
		ID:                 consultationID,
		ConsultationCode:   code,
		PatientID:          patientID,
		DoctorID:           req.DoctorID,
		ScheduledStart:     req.ScheduledStart,
		MaxDurationSeconds: 1800,
		Price:              price,
		Status:             "PENDING_PAYMENT",
		CreatedAt:          now,
		UpdatedAt:          now,
	}

	if err := s.repo.CreateConsultation(ctx, c); err != nil {
		return nil, err
	}

	return &CreateConsultationResponse{
		ConsultationID:   consultationID,
		ConsultationCode: code,
		Status:           "PENDING_PAYMENT",
		Price:            price,
		PaymentDetails: ConsultationPaymentDetails{
			OrderID:     orderID,
			SnapToken:   "snap-token-" + consultationID.String()[:8],
			RedirectURL: "https://app.sandbox.midtrans.com/snap/v2/vtweb/" + consultationID.String()[:8],
		},
	}, nil
}

func (s *consultationService) GetConsultation(ctx context.Context, id uuid.UUID) (*Consultation, error) {
	return s.repo.GetConsultationByID(ctx, id)
}

func (s *consultationService) GenerateWSTicket(ctx context.Context, userID uuid.UUID, consultationID uuid.UUID) (*WSTicketResponse, error) {
	return s.GenerateWSTicketWithRole(ctx, userID, "PATIENT", consultationID)
}

func (s *consultationService) GenerateWSTicketWithRole(ctx context.Context, userID uuid.UUID, role string, consultationID uuid.UUID) (*WSTicketResponse, error) {
	randomBytes := make([]byte, 20)
	if _, err := rand.Read(randomBytes); err != nil {
		return nil, fmt.Errorf("generate random ticket error: %w", err)
	}
	ticketToken := hex.EncodeToString(randomBytes)

	key := fmt.Sprintf("ticket:ws:%s", ticketToken)
	val := fmt.Sprintf("%s:%s:%s", userID.String(), consultationID.String(), role)

	if err := s.redis.Set(ctx, key, val, 30*time.Second).Err(); err != nil {
		return nil, fmt.Errorf("store ws ticket error: %w", err)
	}

	return &WSTicketResponse{
		Ticket:           ticketToken,
		WSEndpoint:       "/ws/consultations",
		ExpiresInSeconds: 30,
	}, nil
}

func (s *consultationService) ValidateAndConsumeWSTicket(ctx context.Context, token string) (uuid.UUID, uuid.UUID, error) {
	u, c, _, err := s.ValidateAndConsumeWSTicketWithRole(ctx, token)
	return u, c, err
}

func (s *consultationService) ValidateAndConsumeWSTicketWithRole(ctx context.Context, token string) (uuid.UUID, uuid.UUID, string, error) {
	key := fmt.Sprintf("ticket:ws:%s", token)

	luaScript := `
		local val = redis.call('GET', KEYS[1])
		if val then
			redis.call('DEL', KEYS[1])
			return val
		else
			return nil
		end
	`

	res, err := s.redis.Eval(ctx, luaScript, []string{key}).Result()
	if err != nil || res == nil {
		return uuid.Nil, uuid.Nil, "", ErrInvalidWSTicket
	}

	valStr, ok := res.(string)
	if !ok || valStr == "" {
		return uuid.Nil, uuid.Nil, "", ErrInvalidWSTicket
	}

	parts := strings.Split(valStr, ":")
	if len(parts) < 2 {
		return uuid.Nil, uuid.Nil, "", ErrInvalidWSTicket
	}

	userUUID, err1 := uuid.Parse(parts[0])
	consultationUUID, err2 := uuid.Parse(parts[1])
	if err1 != nil || err2 != nil {
		return uuid.Nil, uuid.Nil, "", ErrInvalidWSTicket
	}

	role := "PATIENT"
	if len(parts) >= 3 && parts[2] != "" {
		role = parts[2]
	}

	return userUUID, consultationUUID, role, nil
}

func (s *consultationService) EngageSession(ctx context.Context, id uuid.UUID) error {
	c, err := s.repo.GetConsultationByID(ctx, id)
	if err != nil {
		return err
	}

	if c.ActualStartedAt == nil {
		if err := s.repo.StartConsultationSession(ctx, id); err != nil {
			return err
		}

		channelName := fmt.Sprintf("consultation:channel:%s", id.String())
		payload, _ := json.Marshal(map[string]any{
			"consultation_id":      id.String(),
			"max_duration_seconds": 1800,
			"started_at":           time.Now(),
		})
		envelope := map[string]any{
			"sender_id": "00000000-0000-0000-0000-000000000000",
			"event":     "SESSION_ENGAGED",
			"payload":   payload,
		}
		bytes, _ := json.Marshal(envelope)
		_ = s.redis.Publish(ctx, channelName, bytes).Err()
	}

	return nil
}

func (s *consultationService) GetICEServers(ctx context.Context) ([]ICEServerConfig, error) {
	servers := []ICEServerConfig{
		{
			URLs: []string{
				"stun:stun.l.google.com:19302",
				"stun:stun1.l.google.com:19302",
			},
		},
	}
	return servers, nil
}

func (s *consultationService) ListUserConsultations(ctx context.Context, userID uuid.UUID, role string) ([]Consultation, error) {
	return s.repo.ListConsultationsByUser(ctx, userID, role)
}

func (s *consultationService) SaveMessage(ctx context.Context, msg *Message) error {
	return s.repo.SaveMessage(ctx, msg)
}

func (s *consultationService) ListMessages(ctx context.Context, consultationID uuid.UUID, limit int) ([]Message, error) {
	return s.repo.ListMessages(ctx, consultationID, limit)
}

func (s *consultationService) FileSummary(ctx context.Context, id uuid.UUID, summary string, prescriptionData any) error {
	var prescJSON []byte
	var err error
	if prescriptionData != nil {
		prescJSON, err = json.Marshal(prescriptionData)
		if err != nil {
			return fmt.Errorf("marshal prescription data error: %w", err)
		}
	}
	return s.repo.FileSummary(ctx, id, summary, prescJSON)
}
