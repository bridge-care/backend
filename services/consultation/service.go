package consultation

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"

	paymentcontract "github.com/bridge-care/backend/internal/contracts/payment"
	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/platform/authz"
	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/realtime"
	"github.com/bridge-care/backend/internal/platform/sessionstate"
)

const (
	WarningScheduleZSetKey     = "consultation:schedule:warnings"
	TerminationScheduleZSetKey = "consultation:schedule:terminations"
	WarnedGuardKeyPrefix       = "consultation:warned:"
	wsTicketPrefix             = "ticket:ws:consultation:"
)

var (
	wsTicketHexRegex      = regexp.MustCompile(`^[0-9a-f]{40}$`)
	attachmentURLRegex    = regexp.MustCompile(`^/api/v1/uploads/([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})$`)
	ErrInvalidWSTicket    = errors.New("invalid or expired websocket ticket")
	ErrValidation         = errors.New("invalid consultation request parameters")
	ErrProviderUnverified = errors.New("doctor provider is not verified")
	ErrAttachmentRejected = errors.New("consultation attachment rejected")
)

type PaymentInitiator = paymentcontract.Initiator

type Service struct {
	repo             *Repository
	redis            *redis.Client
	paymentInitiator PaymentInitiator
	broker           realtime.Broker
	cfg              *config.Config
}

func NewService(repo *Repository, redisClient *redis.Client, paymentInitiator PaymentInitiator, broker realtime.Broker, cfg *config.Config) *Service {
	if broker == nil && redisClient != nil {
		broker = realtime.NewBroker(redisClient)
	}
	return &Service{
		repo:             repo,
		redis:            redisClient,
		paymentInitiator: paymentInitiator,
		broker:           broker,
		cfg:              cfg,
	}
}

func (s *Service) CreateConsultation(ctx context.Context, patientID uuid.UUID, req *CreateConsultationRequest) (*CreateConsultationResponse, error) {
	if req.DoctorID == uuid.Nil {
		return nil, fmt.Errorf("%w: doctor_id is required", ErrValidation)
	}
	doctor, err := s.repo.GetDoctorProvider(ctx, req.DoctorID)
	if err != nil {
		return nil, err
	}
	if !doctor.IsVerified {
		return nil, ErrProviderUnverified
	}
	price := doctor.HourlyRate.Round(0)
	if !price.IsPositive() {
		return nil, fmt.Errorf("%w: doctor consultation rate must be positive", ErrValidation)
	}

	now := time.Now().UTC()
	targetTime := now
	if req.ScheduledStart != nil {
		if req.ScheduledStart.Before(now.Add(-5 * time.Minute)) {
			return nil, fmt.Errorf("%w: scheduled_start cannot be in the past", ErrValidation)
		}
		targetTime = req.ScheduledStart.UTC()
	}

	contact, err := s.repo.GetCustomerContact(ctx, patientID)
	if err != nil {
		return nil, err
	}
	targetJakarta := targetTime.In(jakartaZone)
	consultationID := uuid.New()
	code := fmt.Sprintf("TC-%s-%s", now.Format("20060102"), consultationID.String()[:8])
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

	lockKey := DoctorQuotaLockKey(req.DoctorID, targetJakarta)
	if err := s.repo.CreateConsultationWithQuotaTx(ctx, c, lockKey, targetJakarta); err != nil {
		return nil, err
	}

	orderID := "ORDER-" + code
	snapToken, redirectURL, err := s.initiateSnap(ctx, patientID, contact, consultationID, orderID, c.Price)
	if err != nil {
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer stop()
		cancelErr := s.repo.CancelPendingConsultation(cleanup, consultationID)
		return nil, errors.Join(paymentcontract.ErrSnapUnavailable, err, cancelErr)
	}

	return &CreateConsultationResponse{
		ConsultationID:   consultationID,
		ConsultationCode: code,
		Status:           "PENDING_PAYMENT",
		Price:            c.Price,
		PaymentDetails: ConsultationPaymentDetails{
			OrderID:     orderID,
			SnapToken:   snapToken,
			RedirectURL: redirectURL,
		},
	}, nil
}

func (s *Service) initiateSnap(ctx context.Context, patientID uuid.UUID, contact *CustomerContact, consultationID uuid.UUID, orderID string, amount decimal.Decimal) (string, string, error) {
	if s.paymentInitiator == nil {
		return "snap-token-" + consultationID.String()[:8], "https://app.sandbox.midtrans.com/snap/v2/vtweb/" + consultationID.String()[:8], nil
	}
	snapReq := &paymentcontract.CreateSnapTokenRequest{
		PatientID:      patientID,
		OrderID:        orderID,
		ConsultationID: &consultationID,
		GrossAmount:    amount,
	}
	snapReq.Customer.FullName = contact.FullName
	snapReq.Customer.Email = contact.Email
	snapReq.Customer.Phone = contact.Phone

	resp, err := s.paymentInitiator.CreateSnapTransaction(ctx, snapReq)
	if err != nil {
		return "", "", fmt.Errorf("initiate consultation payment error: %w", err)
	}
	return resp.Token, resp.RedirectURL, nil
}

func (s *Service) GetDoctorSchedules(ctx context.Context, doctorID uuid.UUID, dateStr string) ([]DoctorSchedule, error) {
	targetDate, err := ParseScheduleDate(dateStr)
	if err != nil {
		return nil, err
	}
	return s.repo.ListDoctorSchedules(ctx, doctorID, targetDate)
}

func (s *Service) UpdateMySchedules(ctx context.Context, sub authz.Subject, req *UpsertDoctorSchedulesRequest) ([]DoctorSchedule, error) {
	if sub.Role != "DOCTOR" || sub.ProviderID == nil {
		return nil, authz.ErrAccessDenied
	}
	if !sub.IsVerified {
		return nil, authz.ErrUnverifiedProvider
	}
	normalized, err := NormalizeAndValidateSchedules(req.Schedules)
	if err != nil {
		return nil, err
	}
	saved, err := s.repo.ReplaceDoctorSchedulesTx(ctx, *sub.ProviderID, normalized, audit.Actor{UserID: sub.UserID, Role: sub.Role})
	if err != nil {
		return nil, err
	}
	return saved, nil
}

func (s *Service) GetConsultationAuthorized(ctx context.Context, sub authz.Subject, id uuid.UUID) (*Consultation, error) {
	c, err := s.repo.GetConsultationByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := authorizeAccess(sub, c); err != nil {
		return nil, err
	}
	return c, nil
}

func (s *Service) ListUserConsultations(ctx context.Context, sub authz.Subject) ([]Consultation, error) {
	return s.repo.ListConsultationsBySubject(ctx, sub)
}

func (s *Service) ListMessagesAuthorized(ctx context.Context, sub authz.Subject, consultationID uuid.UUID, limit int) ([]Message, error) {
	c, err := s.repo.GetConsultationByID(ctx, consultationID)
	if err != nil {
		return nil, err
	}
	if err := authorizeAccess(sub, c); err != nil {
		return nil, err
	}
	return s.repo.ListMessages(ctx, consultationID, limit)
}

func (s *Service) SaveMessage(ctx context.Context, msg *Message) error {
	return s.repo.SaveMessage(ctx, msg)
}

func (s *Service) GetConsultationStatus(ctx context.Context, id uuid.UUID) (string, error) {
	return s.repo.GetConsultationStatus(ctx, id)
}

func (s *Service) ValidateUploadedAttachment(ctx context.Context, userID uuid.UUID, fileURL string) error {
	matches := attachmentURLRegex.FindStringSubmatch(strings.TrimSpace(fileURL))
	if len(matches) != 2 {
		return ErrAttachmentRejected
	}
	fileID, err := uuid.Parse(matches[1])
	if err != nil || fileID == uuid.Nil {
		return ErrAttachmentRejected
	}
	owned, err := s.repo.IsOwnedByUser(ctx, fileID, userID)
	if err != nil {
		return err
	}
	if !owned {
		return ErrAttachmentRejected
	}
	return nil
}

type wsTicket struct {
	Session        sessionstate.Session `json:"session"`
	ConsultationID uuid.UUID            `json:"consultation_id"`
	Role           string               `json:"role"`
	UserID         uuid.UUID            `json:"-"`
}

func statusAllowsRoom(status string) bool {
	return status == "PAID_WAITING_DOCTOR" || status == "ACTIVE"
}

func (s *Service) GenerateWSTicket(ctx context.Context, sub authz.Subject, consultationID uuid.UUID, session sessionstate.Session) (*WSTicketResponse, error) {
	c, err := s.repo.GetConsultationByID(ctx, consultationID)
	if err != nil {
		return nil, err
	}
	if err := authorizeAccess(sub, c); err != nil {
		return nil, err
	}
	if sub.Role == "DOCTOR" && !sub.IsVerified {
		return nil, authz.ErrUnverifiedProvider
	}
	if !statusAllowsRoom(c.Status) {
		return nil, fmt.Errorf("%w: session status %s cannot enter room", ErrInvalidSessionState, c.Status)
	}

	session.UserID = sub.UserID.String()
	val, err := json.Marshal(wsTicket{Session: session, ConsultationID: consultationID, Role: sub.Role})
	if err != nil {
		return nil, fmt.Errorf("encode ws ticket: %w", err)
	}
	randomBytes := make([]byte, 20)
	if _, err := rand.Read(randomBytes); err != nil {
		return nil, fmt.Errorf("generate random ticket error: %w", err)
	}
	ticketToken := hex.EncodeToString(randomBytes)
	if err := s.redis.Set(ctx, wsTicketPrefix+ticketToken, val, 30*time.Second).Err(); err != nil {
		return nil, fmt.Errorf("store ws ticket error: %w", err)
	}
	return &WSTicketResponse{
		Ticket:           ticketToken,
		WSEndpoint:       "/ws/consultations",
		ExpiresInSeconds: 30,
	}, nil
}

func (s *Service) ValidateAndConsumeWSTicket(ctx context.Context, token string) (*wsTicket, error) {
	if !wsTicketHexRegex.MatchString(token) {
		return nil, ErrInvalidWSTicket
	}
	raw, err := s.redis.GetDel(ctx, wsTicketPrefix+token).Bytes()
	var ticket wsTicket
	if err != nil || json.Unmarshal(raw, &ticket) != nil || ticket.ConsultationID == uuid.Nil || ticket.Role == "" {
		return nil, ErrInvalidWSTicket
	}
	ticket.UserID, err = uuid.Parse(ticket.Session.UserID)
	if err != nil || ticket.UserID == uuid.Nil {
		return nil, ErrInvalidWSTicket
	}
	revoked, err := sessionstate.New(s.redis).IsSessionRevoked(ctx, ticket.Session)
	if err != nil || revoked {
		return nil, ErrInvalidWSTicket
	}
	status, err := s.GetConsultationStatus(ctx, ticket.ConsultationID)
	if err != nil || !statusAllowsRoom(status) {
		return nil, ErrInvalidWSTicket
	}
	return &ticket, nil
}

func (s *Service) EngageSession(ctx context.Context, id uuid.UUID) error {
	startedAt, maxDuration, err := s.repo.StartConsultationSession(ctx, id)
	if err != nil || startedAt == nil {
		return err
	}

	ScheduleSessionTimers(ctx, s.redis, id, *startedAt, maxDuration)
	if s.broker != nil {
		channelName := fmt.Sprintf("consultation:channel:%s", id.String())
		_ = s.broker.Publish(ctx, channelName, uuid.Nil, "SESSION_ENGAGED", map[string]any{
			"consultation_id":      id.String(),
			"max_duration_seconds": maxDuration,
			"started_at":           startedAt.UTC(),
		})
	}
	return nil
}

func (s *Service) EndConsultation(ctx context.Context, sub authz.Subject, id uuid.UUID) (*EndConsultationResponse, error) {
	c, err := s.repo.GetConsultationByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := authorizeDoctorOwner(sub, c); err != nil {
		return nil, err
	}
	if c.Status != "ACTIVE" {
		return nil, fmt.Errorf("%w: only ACTIVE session can be ended", ErrInvalidSessionState)
	}
	endedAt, err := s.repo.EndConsultationEarly(ctx, id, audit.Actor{UserID: sub.UserID, Role: sub.Role})
	if err != nil {
		return nil, err
	}

	RemoveSessionTimers(ctx, s.redis, id)
	s.publishTermination(ctx, id, "ENDED_BY_DOCTOR", "Sesi telekonsultasi telah diakhiri oleh dokter.")
	return &EndConsultationResponse{
		ConsultationID: id,
		Status:         "CONSULTATION_ENDED",
		EndedAt:        endedAt.UTC(),
	}, nil
}

func (s *Service) FileSummary(ctx context.Context, sub authz.Subject, id uuid.UUID, req *FileSummaryRequest) error {
	if strings.TrimSpace(req.MedicalSummary) == "" {
		return fmt.Errorf("%w: medical_summary is required", ErrValidation)
	}
	c, err := s.repo.GetConsultationByID(ctx, id)
	if err != nil {
		return err
	}
	if err := authorizeDoctorOwner(sub, c); err != nil {
		return err
	}

	inGrace := isWithinSummaryGraceWindow(c, time.Now().UTC())
	if c.Status != "CONSULTATION_ENDED" && !inGrace {
		return fmt.Errorf("%w: summary requires CONSULTATION_ENDED or final 15s grace window", ErrInvalidSessionState)
	}

	var prescJSON []byte
	if req.PrescriptionData != nil {
		prescJSON, err = json.Marshal(req.PrescriptionData)
		if err != nil {
			return fmt.Errorf("marshal prescription data error: %w", err)
		}
	}
	if err := s.repo.FileSummary(ctx, id, strings.TrimSpace(req.MedicalSummary), prescJSON, audit.Actor{UserID: sub.UserID, Role: sub.Role}); err != nil {
		return err
	}
	if inGrace {
		RemoveSessionTimers(ctx, s.redis, id)
		s.publishTermination(ctx, id, "SUMMARY_FILED_AT_GRACE_WINDOW", "Sesi telekonsultasi telah diselesaikan.")
	}
	return nil
}

func (s *Service) GetICEServers(ctx context.Context, sub authz.Subject, consultationID uuid.UUID) ([]ICEServerConfig, error) {
	c, err := s.repo.GetConsultationByID(ctx, consultationID)
	if err != nil {
		return nil, err
	}
	if err := authorizeAccess(sub, c); err != nil {
		return nil, err
	}
	if c.Status != "PAID_WAITING_DOCTOR" && c.Status != "ACTIVE" {
		return nil, fmt.Errorf("%w: session status %s cannot request ICE credentials", ErrInvalidSessionState, c.Status)
	}
	maxTTL := c.MaxDurationSeconds
	if maxTTL <= 0 {
		maxTTL = 1800
	}
	if c.ActualStartedAt != nil {
		elapsed := int(time.Since(c.ActualStartedAt.UTC()).Seconds())
		remaining := maxTTL - elapsed
		if remaining < 60 {
			remaining = 60
		}
		maxTTL = remaining
	}
	return buildICEServers(s.cfg, sub.UserID, maxTTL), nil
}

func (s *Service) publishTermination(ctx context.Context, id uuid.UUID, reason, message string) {
	if s.broker == nil {
		return
	}
	channelName := fmt.Sprintf("consultation:channel:%s", id.String())
	_ = s.broker.Publish(ctx, channelName, uuid.Nil, "SESSION_TERMINATED", terminationData(id, reason, message))
}

func terminationData(id uuid.UUID, reason, message string) map[string]string {
	return map[string]string{
		"consultation_id": id.String(),
		"reason":          reason,
		"message":         message,
	}
}
