package booking

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/domain/payment"
	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/platform/authz"
)

var (
	ErrSlotAlreadyLocked      = errors.New("the selected provider time slot is currently being held or has been booked")
	ErrInvalidTimeRange       = errors.New("slot must be 1 or 2 exact hours between 08:00 and 18:00 Asia/Jakarta")
	ErrInvalidDate            = errors.New("date must be formatted as YYYY-MM-DD")
	ErrProviderUnverified     = errors.New("healthcare provider is not verified")
	ErrValidation             = errors.New("invalid booking request parameters")
	ErrInvalidTransition      = errors.New("invalid booking status transition")
	ErrSummaryInvalidState    = errors.New("action summary requires booking status IN_SERVICE or COMPLETED")
	ErrTooManyPendingBookings = errors.New("maximum pending payment bookings reached")
)

const maxPendingBookingsPerPatient = 3

type PaymentInitiator interface {
	CreateSnapTransaction(ctx context.Context, req *payment.CreateSnapTokenRequest) (*payment.CreateSnapTokenResponse, error)
}

type Service struct {
	repo             *Repository
	redis            *redis.Client
	paymentInitiator PaymentInitiator
	eval             *authz.Evaluator
	audit            audit.Logger
}

func NewService(repo *Repository, redisClient *redis.Client, paymentInitiator PaymentInitiator) *Service {
	return &Service{
		repo:             repo,
		redis:            redisClient,
		paymentInitiator: paymentInitiator,
		eval:             authz.NewEvaluator(),
	}
}

func (s *Service) SetAuditLogger(a audit.Logger) {
	s.audit = a
}

func (s *Service) recordAudit(userID *uuid.UUID, actorName, role, action, desc, entityType, entityID string, changes map[string]any) {
	if s.audit == nil {
		return
	}
	s.audit.RecordAsync(audit.Entry{
		UserID: userID, ActorName: actorName, UserRole: role, Action: action,
		Description: desc, EntityType: entityType, EntityID: entityID, Changes: changes,
	})
}

func (s *Service) ListServices(ctx context.Context) ([]ServiceCatalog, error) {
	return s.repo.ListServices(ctx)
}

func (s *Service) ListProviders(ctx context.Context, role string, specialization string, page int, limit int) ([]ProviderSummary, int, error) {
	page, limit = normalizePagination(page, limit)
	return s.repo.ListProviders(ctx, strings.ToUpper(strings.TrimSpace(role)), strings.TrimSpace(specialization), page, limit)
}

func (s *Service) GetProviderSlots(ctx context.Context, providerID uuid.UUID, dateStr string) (*ProviderSlotsResponse, error) {
	if _, err := s.repo.GetProviderByID(ctx, providerID); err != nil {
		return nil, err
	}
	dayStart, dayEnd, windows, err := BuildDailySlotWindows(dateStr)
	if err != nil {
		return nil, err
	}
	occupied, err := s.repo.GetOccupiedPeriods(ctx, providerID, dayStart, dayEnd)
	if err != nil {
		return nil, err
	}
	lockFlags := s.checkRedisSlotKeys(ctx, providerID, windows)
	for i := range windows {
		if lockFlags[i] || hasOccupiedOverlap(windows[i].StartTime, windows[i].EndTime, occupied) {
			windows[i].IsAvailable = false
		}
	}
	return &ProviderSlotsResponse{
		ProviderID: providerID,
		Date:       dayStart.In(jakartaZone).Format("2006-01-02"),
		Slots:      windows,
	}, nil
}

func (s *Service) CreateBooking(ctx context.Context, patientID uuid.UUID, req *CreateBookingRequest) (*CreateBookingResponse, error) {
	durationHours, err := ValidateSlotWindow(req.StartTime, req.EndTime)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.ServiceAddress) == "" {
		return nil, fmt.Errorf("%w: service_address is required", ErrValidation)
	}
	pendingCount, err := s.repo.CountPendingBookingsByPatient(ctx, patientID)
	if err != nil {
		return nil, err
	}
	if pendingCount >= maxPendingBookingsPerPatient {
		return nil, ErrTooManyPendingBookings
	}
	provider, err := s.repo.GetProviderByID(ctx, req.HealthcareProviderID)
	if err != nil {
		return nil, err
	}
	if !provider.IsVerified {
		return nil, ErrProviderUnverified
	}
	hourlyRate, err := s.repo.ResolveHourlyRate(ctx, req.HealthcareProviderID, req.ServiceID, provider.HourlyRate)
	if err != nil {
		return nil, err
	}

	return s.persistAndInitiatePayment(ctx, patientID, req, hourlyRate, durationHours)
}

func (s *Service) persistAndInitiatePayment(ctx context.Context, patientID uuid.UUID, req *CreateBookingRequest, hourlyRate decimal.Decimal, durationHours int64) (*CreateBookingResponse, error) {
	contact, err := s.repo.GetCustomerContact(ctx, patientID)
	if err != nil {
		return nil, err
	}
	bookingID := uuid.New()
	b := buildNewBooking(bookingID, patientID, req, hourlyRate, durationHours)
	if !b.TotalPrice.IsPositive() {
		return nil, fmt.Errorf("%w: total price must be at least one rupiah", ErrValidation)
	}
	if err := AcquireSlotLocks(ctx, s.redis, req.HealthcareProviderID, bookingID, req.StartTime, req.EndTime); err != nil {
		return nil, err
	}

	if err := s.repo.CreateBookingTx(ctx, b); err != nil {
		ReleaseSlotLocks(ctx, s.redis, req.HealthcareProviderID, bookingID, req.StartTime, req.EndTime)
		return nil, err
	}

	orderID := "ORDER-" + b.BookingCode
	snapToken, redirectURL, err := s.initiateSnap(ctx, patientID, contact, b.ID, orderID, b.TotalPrice)
	if err != nil {
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer stop()
		cancelErr := s.repo.UpdateBookingStatusConditional(cleanup, b.ID, "PENDING_PAYMENT", "CANCELLED")
		ReleaseSlotLocks(cleanup, s.redis, req.HealthcareProviderID, bookingID, req.StartTime, req.EndTime)
		return nil, errors.Join(payment.ErrSnapUnavailable, err, cancelErr)
	}
	s.recordAudit(&patientID, patientID.String(), "PATIENT", "BOOKING_CREATED", audit.FormatBookingCreated(patientID.String(), b.BookingCode, req.HealthcareProviderID.String()), "HOME_CARE_BOOKING", b.ID.String(), map[string]any{"order_id": orderID, "total_price": b.TotalPrice})

	return &CreateBookingResponse{
		BookingID:     b.ID,
		BookingCode:   b.BookingCode,
		Status:        b.Status,
		TotalPrice:    b.TotalPrice,
		LockExpiresAt: b.CreatedAt.Add(15 * time.Minute),
		PaymentDetails: BookingPaymentDetails{
			OrderID:     orderID,
			SnapToken:   snapToken,
			RedirectURL: redirectURL,
		},
	}, nil
}

func (s *Service) initiateSnap(ctx context.Context, patientID uuid.UUID, contact CustomerContact, bookingID uuid.UUID, orderID string, totalPrice decimal.Decimal) (string, string, error) {
	if s.paymentInitiator == nil {
		return "snap-token-" + bookingID.String()[:8], "https://app.sandbox.midtrans.com/snap/v2/vtweb/" + bookingID.String()[:8], nil
	}
	snapReq := &payment.CreateSnapTokenRequest{
		PatientID:   patientID,
		OrderID:     orderID,
		BookingID:   &bookingID,
		GrossAmount: totalPrice,
	}
	snapReq.Customer.FullName = contact.FullName
	snapReq.Customer.Email = contact.Email
	snapReq.Customer.Phone = contact.Phone

	resp, err := s.paymentInitiator.CreateSnapTransaction(ctx, snapReq)
	if err != nil {
		return "", "", fmt.Errorf("initiate payment snap error: %w", err)
	}
	return resp.Token, resp.RedirectURL, nil
}

func (s *Service) ListBookings(ctx context.Context, sub authz.Subject, status string, page int, limit int) ([]HomeCareBooking, int, error) {
	page, limit = normalizePagination(page, limit)
	filter := BookingListFilter{
		Status: strings.ToUpper(strings.TrimSpace(status)),
		Page:   page,
		Limit:  limit,
	}
	switch sub.Role {
	case "PATIENT":
		filter.PatientID = &sub.UserID
	case "DOCTOR", "NURSE", "PHYSIOTHERAPIST":
		if sub.ProviderID == nil {
			return []HomeCareBooking{}, 0, nil
		}
		filter.ProviderID = sub.ProviderID
	case "ADMIN":
	default:
		return nil, 0, authz.ErrAccessDenied
	}
	return s.repo.ListBookings(ctx, filter)
}

func (s *Service) GetBookingAuthorized(ctx context.Context, sub authz.Subject, bookingID uuid.UUID) (*HomeCareBooking, error) {
	b, err := s.repo.GetBookingByID(ctx, bookingID)
	if err != nil {
		return nil, err
	}
	res := authz.Resource{
		Type:               "booking",
		OwnerID:            b.PatientID,
		AssignedProviderID: &b.HealthcareProviderID,
		Status:             b.Status,
	}
	if err := s.eval.Authorize(sub, res, authz.ActionRead); err != nil {
		return nil, err
	}
	return b, nil
}

func (s *Service) MutateBookingStatus(ctx context.Context, sub authz.Subject, bookingID uuid.UUID, rawNextStatus string) (*BookingStatusMutationResponse, error) {
	nextStatus := strings.ToUpper(strings.TrimSpace(rawNextStatus))
	b, err := s.repo.GetBookingByID(ctx, bookingID)
	if err != nil {
		return nil, err
	}
	if err := s.authorizeStatusChange(sub, b, nextStatus); err != nil {
		return nil, err
	}
	if !isAllowedStatusTransition(b.Status, nextStatus) {
		return nil, ErrInvalidTransition
	}
	effectiveNextStatus := nextStatus
	if b.Status == "CONFIRMED" && nextStatus == "CANCELLED" {
		effectiveNextStatus = "REQUIRES_REFUND"
	}
	if err := s.repo.UpdateBookingStatusConditional(ctx, b.ID, b.Status, effectiveNextStatus); err != nil {
		return nil, err
	}
	if effectiveNextStatus == "CANCELLED" || effectiveNextStatus == "REQUIRES_REFUND" {
		ReleaseSlotLocks(ctx, s.redis, b.HealthcareProviderID, b.ID, b.StartTime, b.EndTime)
	}
	s.recordAudit(&sub.UserID, sub.UserID.String(), sub.Role, "BOOKING_STATUS_MUTATED", fmt.Sprintf("Status reservasi %s berubah dari %s menjadi %s", b.BookingCode, b.Status, effectiveNextStatus), "HOME_CARE_BOOKING", b.ID.String(), map[string]any{"from": b.Status, "to": effectiveNextStatus})
	return &BookingStatusMutationResponse{
		BookingID:      b.ID,
		PreviousStatus: b.Status,
		CurrentStatus:  effectiveNextStatus,
	}, nil
}

func (s *Service) CreateActionSummary(ctx context.Context, sub authz.Subject, bookingID uuid.UUID, req *CreateSummaryRequest) (*ActionSummary, error) {
	b, err := s.repo.GetBookingByID(ctx, bookingID)
	if err != nil {
		return nil, err
	}
	if err := authorizeSummaryAuthor(sub, b.HealthcareProviderID); err != nil {
		return nil, err
	}
	if b.Status != "IN_SERVICE" && b.Status != "COMPLETED" {
		return nil, ErrSummaryInvalidState
	}
	if err := validateSummaryRequest(req); err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	summary := &ActionSummary{
		ID:                   uuid.New(),
		BookingID:            b.ID,
		HealthcareProviderID: b.HealthcareProviderID,
		BloodPressure:        strings.TrimSpace(req.BloodPressure),
		HeartRateBPM:         req.HeartRateBPM,
		TemperatureCelsius:   req.TemperatureCelsius,
		OxygenSaturation:     req.OxygenSaturation,
		ClinicalNotes:        strings.TrimSpace(req.ClinicalNotes),
		Recommendations:      req.Recommendations,
		RecordedAt:           now,
		CreatedAt:            now,
		UpdatedAt:            now,
	}
	if err := s.repo.CreateActionSummary(ctx, summary); err != nil {
		return nil, err
	}
	s.recordAudit(&sub.UserID, sub.UserID.String(), sub.Role, "BOOKING_SUMMARY_FILED", "Tenaga kesehatan mencatat ringkasan tindakan untuk reservasi "+b.BookingCode, "HOME_CARE_BOOKING", b.ID.String(), map[string]any{"summary_id": summary.ID})
	return summary, nil
}

func (s *Service) checkRedisSlotKeys(ctx context.Context, providerID uuid.UUID, windows []SlotWindow) []bool {
	locked := make([]bool, len(windows))
	if s.redis == nil || len(windows) == 0 {
		return locked
	}
	keys := make([]string, len(windows))
	for i, w := range windows {
		keys[i] = fmt.Sprintf("lock:slot:%s:%d", providerID, w.StartTime.UTC().Unix())
	}
	vals, err := s.redis.MGet(ctx, keys...).Result()
	if err != nil {
		return locked
	}
	for i, v := range vals {
		if v != nil {
			locked[i] = true
		}
	}
	return locked
}

func (s *Service) authorizeStatusChange(sub authz.Subject, b *HomeCareBooking, nextStatus string) error {
	res := authz.Resource{
		Type:               "booking",
		OwnerID:            b.PatientID,
		AssignedProviderID: &b.HealthcareProviderID,
		Status:             b.Status,
	}
	if sub.Role == "ADMIN" {
		return nil
	}
	if sub.Role == "PATIENT" && nextStatus == "CANCELLED" {
		return s.eval.Authorize(sub, res, authz.ActionCancel)
	}
	return s.eval.Authorize(sub, res, authz.ActionMutateStatus)
}

func authorizeSummaryAuthor(sub authz.Subject, assignedProviderID uuid.UUID) error {
	if sub.Role == "ADMIN" {
		return nil
	}
	if sub.Role != "DOCTOR" && sub.Role != "NURSE" && sub.Role != "PHYSIOTHERAPIST" {
		return authz.ErrAccessDenied
	}
	if !sub.IsVerified {
		return authz.ErrUnverifiedProvider
	}
	if sub.ProviderID == nil || *sub.ProviderID != assignedProviderID {
		return authz.ErrUnassignedProvider
	}
	return nil
}

func validateSummaryRequest(req *CreateSummaryRequest) error {
	if strings.TrimSpace(req.BloodPressure) == "" || strings.TrimSpace(req.ClinicalNotes) == "" {
		return fmt.Errorf("%w: blood_pressure and clinical_notes are required", ErrValidation)
	}
	if req.HeartRateBPM <= 0 || req.HeartRateBPM > 300 {
		return fmt.Errorf("%w: heart_rate_bpm out of range", ErrValidation)
	}
	minTemp := decimal.RequireFromString("30.0")
	maxTemp := decimal.RequireFromString("45.0")
	if req.TemperatureCelsius.LessThan(minTemp) || req.TemperatureCelsius.GreaterThan(maxTemp) {
		return fmt.Errorf("%w: temperature_celsius out of range", ErrValidation)
	}
	if req.OxygenSaturation != nil && (*req.OxygenSaturation < 0 || *req.OxygenSaturation > 100) {
		return fmt.Errorf("%w: oxygen_saturation out of range", ErrValidation)
	}
	return nil
}

func buildNewBooking(bookingID uuid.UUID, patientID uuid.UUID, req *CreateBookingRequest, hourlyRate decimal.Decimal, durationHours int64) *HomeCareBooking {
	now := time.Now().UTC()
	totalPrice := hourlyRate.Mul(decimal.NewFromInt(durationHours)).Round(0)
	bookingCode := fmt.Sprintf("HC-%s-%s", now.Format("20060102"), bookingID.String()[:8])
	return &HomeCareBooking{
		ID:                   bookingID,
		BookingCode:          bookingCode,
		PatientID:            patientID,
		HealthcareProviderID: req.HealthcareProviderID,
		ServiceID:            req.ServiceID,
		StartTime:            req.StartTime.UTC(),
		EndTime:              req.EndTime.UTC(),
		ServiceAddress:       strings.TrimSpace(req.ServiceAddress),
		ServiceLatitude:      req.ServiceLatitude,
		ServiceLongitude:     req.ServiceLongitude,
		BasePrice:            hourlyRate,
		TotalPrice:           totalPrice,
		Status:               "PENDING_PAYMENT",
		CreatedAt:            now,
		UpdatedAt:            now,
	}
}

func hasOccupiedOverlap(start time.Time, end time.Time, periods []OccupiedPeriod) bool {
	for _, p := range periods {
		if start.Before(p.EndTime) && end.After(p.StartTime) {
			return true
		}
	}
	return false
}

func isAllowedStatusTransition(current string, next string) bool {
	switch current {
	case "PENDING_PAYMENT":
		return next == "CANCELLED"
	case "CONFIRMED":
		return next == "IN_TRANSIT" || next == "CANCELLED"
	case "IN_TRANSIT":
		return next == "IN_SERVICE"
	case "IN_SERVICE":
		return next == "COMPLETED"
	default:
		return false
	}
}

func normalizePagination(page int, limit int) (int, int) {
	if page < 1 {
		page = 1
	}
	if limit < 1 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	return page, limit
}
