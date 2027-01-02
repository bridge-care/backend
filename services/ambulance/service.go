package ambulance

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"

	paymentcontract "github.com/bridge-care/backend/internal/contracts/payment"
	"github.com/bridge-care/backend/internal/platform/authz"
	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/logger"
	"github.com/bridge-care/backend/internal/platform/realtime"
	"github.com/bridge-care/backend/internal/platform/sessionstate"
)

const maxTelemetrySpeedKMPH = 180.0

var (
	wsTicketHexRegex    = regexp.MustCompile(`^[0-9a-f]{40}$`)
	ErrOutOfServiceArea = errors.New("coordinates provided are outside the operational bounding box")
	ErrValidation       = errors.New("invalid ambulance request parameters")
	ErrInvalidWSTicket  = errors.New("invalid or expired ambulance websocket ticket")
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

func (s *Service) ValidateCoverageFallback(lat, lon float64) bool {
	return PointInPolygon(lat, lon, DefaultDKIPolygon())
}

func (s *Service) CreateRequest(ctx context.Context, patientID uuid.UUID, req *CreateAmbulanceRequest) (*CreateAmbulanceResponse, error) {
	if strings.TrimSpace(req.PickupAddress) == "" {
		return nil, fmt.Errorf("%w: pickup_address is required", ErrValidation)
	}
	if !isValidCoordinate(req.PickupLatitude, req.PickupLongitude) {
		return nil, fmt.Errorf("%w: invalid pickup coordinates", ErrValidation)
	}
	if (req.DestinationLatitude != nil) != (req.DestinationLongitude != nil) {
		return nil, fmt.Errorf("%w: destination latitude and longitude must be provided together", ErrValidation)
	}
	if req.DestinationLatitude != nil && !isValidCoordinate(*req.DestinationLatitude, *req.DestinationLongitude) {
		return nil, fmt.Errorf("%w: invalid destination coordinates", ErrValidation)
	}
	if _, err := s.repo.FindCoverageArea(ctx, req.PickupLongitude, req.PickupLatitude); err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	requestID := uuid.New()
	code := fmt.Sprintf("AMB-%s-%s", now.Format("20060102"), requestID.String()[:8])

	var destName *string
	if strings.TrimSpace(req.DestinationHospitalName) != "" {
		trimmed := strings.TrimSpace(req.DestinationHospitalName)
		destName = &trimmed
	}
	r := &Request{
		ID:                      requestID,
		RequestCode:             code,
		PatientID:               patientID,
		PickupAddress:           strings.TrimSpace(req.PickupAddress),
		PickupLatitude:          req.PickupLatitude,
		PickupLongitude:         req.PickupLongitude,
		DestinationHospitalName: destName,
		DestinationLatitude:     req.DestinationLatitude,
		DestinationLongitude:    req.DestinationLongitude,
		Status:                  "SEARCHING_FLEET",
		TotalFare:               decimal.Zero,
		CreatedAt:               now,
		UpdatedAt:               now,
	}

	assignedDetails, err := s.repo.DispatchAndCreateRequestTx(ctx, r)
	if err != nil {
		return nil, err
	}

	s.publishRadarEvent(ctx, "DISPATCH_CREATED", map[string]any{
		"request_id":   r.ID.String(),
		"request_code": r.RequestCode,
		"status":       r.Status,
		"fleet":        assignedDetails,
	})

	return &CreateAmbulanceResponse{
		RequestID:     requestID,
		RequestCode:   code,
		Status:        r.Status,
		AssignedFleet: assignedDetails,
	}, nil
}

func (s *Service) ListFleets(ctx context.Context, sub authz.Subject) ([]FleetStatusItem, error) {
	if sub.Role != "DISPATCHER" && sub.Role != "ADMIN" {
		return nil, authz.ErrAccessDenied
	}
	return s.repo.ListFleets(ctx)
}

func (s *Service) ListRequests(ctx context.Context, sub authz.Subject, status string, page, limit int) ([]Request, int, error) {
	page, limit = normalizePagination(page, limit)
	filter := RequestListFilter{
		Status: strings.ToUpper(strings.TrimSpace(status)),
		Page:   page,
		Limit:  limit,
	}
	switch sub.Role {
	case "ADMIN", "DISPATCHER":
	case "PATIENT":
		filter.PatientID = &sub.UserID
	case "AMBULANCE_DRIVER":
		filter.DriverID = &sub.UserID
	default:
		return nil, 0, authz.ErrAccessDenied
	}
	return s.repo.ListRequests(ctx, filter)
}

func (s *Service) GetRequestAuthorized(ctx context.Context, sub authz.Subject, id uuid.UUID) (*Request, *AssignedFleetDetails, error) {
	req, details, driverID, err := s.repo.GetRequestByID(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	if err := authorizeRequestRead(sub, req, driverID); err != nil {
		return nil, nil, err
	}
	return req, details, nil
}

func (s *Service) SubmitDriverLocation(ctx context.Context, sub authz.Subject, lat, lon float64) (time.Time, error) {
	if sub.Role != "AMBULANCE_DRIVER" {
		return time.Time{}, authz.ErrAccessDenied
	}
	if !isValidCoordinate(lat, lon) {
		return time.Time{}, fmt.Errorf("%w: invalid WGS84 coordinates", ErrValidation)
	}
	fleet, err := s.repo.GetFleetByDriverID(ctx, sub.UserID)
	if err != nil {
		return time.Time{}, err
	}
	if prev, prevErr := s.repo.GetLatestTelemetryPoint(ctx, fleet.ID); prevErr == nil && prev != nil {
		distKM := HaversineKM(prev.Latitude, prev.Longitude, lat, lon)
		elapsed := time.Since(prev.RecordedAt)
		if elapsed > 0 {
			if distKM/elapsed.Hours() > maxTelemetrySpeedKMPH {
				return time.Time{}, fmt.Errorf("%w: unrealistic telemetry speed spike", ErrValidation)
			}
		} else if distKM > 0.5 {
			return time.Time{}, fmt.Errorf("%w: unrealistic telemetry jump", ErrValidation)
		}
	}
	recordedAt, err := s.repo.InsertTelemetryOnly(ctx, fleet.ID, lat, lon)
	if err != nil {
		return time.Time{}, err
	}

	activeReq, _ := s.repo.GetActiveRequestByFleetID(ctx, fleet.ID)
	s.broadcastTelemetry(ctx, fleet, activeReq, lat, lon, recordedAt)
	return recordedAt, nil
}

func (s *Service) broadcastTelemetry(ctx context.Context, fleet *Fleet, activeReq *Request, lat, lon float64, recordedAt time.Time) {
	if s.broker == nil {
		return
	}
	broadcast := LocationBroadcast{
		FleetID:    fleet.ID,
		Latitude:   lat,
		Longitude:  lon,
		Status:     fleet.OperationalStatus,
		RecordedAt: recordedAt,
	}
	if activeReq != nil {
		broadcast.RequestID = &activeReq.ID
		broadcast.Status = activeReq.Status
		distKM := HaversineKM(lat, lon, activeReq.PickupLatitude, activeReq.PickupLongitude)
		if activeReq.Status == "EN_ROUTE_HOSPITAL" && activeReq.DestinationLatitude != nil && activeReq.DestinationLongitude != nil {
			distKM = HaversineKM(lat, lon, *activeReq.DestinationLatitude, *activeReq.DestinationLongitude)
		}
		eta := EstimateETAMinutes(distKM)
		broadcast.EstimatedArrivalMinutes = &eta
		s.publishWSEvent(ctx, "ambulance:channel:request:"+activeReq.ID.String(), "LOCATION_UPDATED", broadcast)
	}
	s.publishWSEvent(ctx, "ambulance:channel:radar", "LOCATION_UPDATED", broadcast)
}

func (s *Service) UpdateStatus(ctx context.Context, sub authz.Subject, id uuid.UUID, rawNextStatus string) (*UpdateStatusResponse, error) {
	nextStatus := strings.ToUpper(strings.TrimSpace(rawNextStatus))
	if nextStatus == "" {
		return nil, fmt.Errorf("%w: status is required", ErrValidation)
	}
	res, err := s.repo.TransitionStatusTx(ctx, id, sub, nextStatus)
	if err != nil {
		return nil, err
	}

	var payDetails *PostServicePayment
	if nextStatus == "ARRIVED_HOSPITAL" && res.TotalFare.GreaterThan(decimal.Zero) {
		_, payDetails, err = s.tryBilling(ctx, &id)
		if err != nil {
			logger.Warn("ambulance_billing_failed", "request_id", id.String())

		}
	}

	s.publishStatusUpdate(ctx, res, payDetails)
	return &UpdateStatusResponse{
		RequestID:      res.RequestID,
		PreviousStatus: res.PreviousStatus,
		CurrentStatus:  res.CurrentStatus,
		TotalFare:      res.TotalFare,
		PaymentDetails: payDetails,
	}, nil
}

func (s *Service) issuePostServicePayment(ctx context.Context, res *TransitionResult) (*PostServicePayment, error) {
	orderID := "ORDER-" + res.RequestCode
	if s.paymentInitiator == nil {
		return &PostServicePayment{
			OrderID:     orderID,
			GrossAmount: res.TotalFare,
			SnapToken:   "snap-token-" + res.RequestID.String()[:8],
			RedirectURL: "https://app.sandbox.midtrans.com/snap/v2/vtweb/" + res.RequestID.String()[:8],
		}, nil
	}
	contact, err := s.repo.readCustomerContact(ctx, res.PatientID)
	if err != nil {
		return nil, err
	}
	snapReq := &paymentcontract.CreateSnapTokenRequest{
		PatientID:          res.PatientID,
		OrderID:            orderID,
		AmbulanceRequestID: &res.RequestID,
		GrossAmount:        res.TotalFare,
	}
	snapReq.Customer.FullName = contact.FullName
	snapReq.Customer.Email = contact.Email
	snapReq.Customer.Phone = contact.Phone
	resp, err := s.paymentInitiator.CreateSnapTransaction(ctx, snapReq)
	if err != nil {
		return nil, fmt.Errorf("create ambulance post-service invoice error: %w", err)
	}
	return &PostServicePayment{
		OrderID:     orderID,
		GrossAmount: res.TotalFare,
		SnapToken:   resp.Token,
		RedirectURL: resp.RedirectURL,
	}, nil
}

func (s *Service) publishStatusUpdate(ctx context.Context, res *TransitionResult, pay *PostServicePayment) {
	if s.broker == nil {
		return
	}
	payload := map[string]any{
		"request_id":      res.RequestID.String(),
		"previous_status": res.PreviousStatus,
		"current_status":  res.CurrentStatus,
		"total_fare":      res.TotalFare,
		"payment_details": pay,
	}
	s.publishWSEvent(ctx, "ambulance:channel:request:"+res.RequestID.String(), "STATUS_UPDATED", payload)
	s.publishWSEvent(ctx, "ambulance:channel:radar", "STATUS_UPDATED", payload)
}

func (s *Service) publishRadarEvent(ctx context.Context, event string, payload any) {
	if s.broker == nil {
		return
	}
	s.publishWSEvent(ctx, "ambulance:channel:radar", event, payload)
}

func (s *Service) publishWSEvent(ctx context.Context, channel, event string, payload any) {
	if err := s.broker.Publish(ctx, channel, uuid.Nil, event, payload); err != nil {
		logger.Warn("ambulance_websocket_publish_failed", "event", event, "channel", channel)
	}
}

type wsTicket struct {
	Session sessionstate.Session `json:"session"`
	Role    string               `json:"role"`
	Scope   string               `json:"scope"`
}

func (s *Service) GenerateWSTicket(ctx context.Context, sub authz.Subject, session sessionstate.Session, req *AmbulanceWSTicketRequest) (*AmbulanceWSTicketResponse, error) {
	scope, err := s.resolveWSScope(ctx, sub, req)
	if err != nil {
		return nil, err
	}
	randomBytes := make([]byte, 20)
	if _, err := rand.Read(randomBytes); err != nil {
		return nil, fmt.Errorf("generate ambulance ws ticket error: %w", err)
	}
	ticketToken := hex.EncodeToString(randomBytes)
	key := "ticket:ws:ambulance:" + ticketToken
	val, err := json.Marshal(wsTicket{Session: session, Role: sub.Role, Scope: scope})
	if err != nil {
		return nil, fmt.Errorf("encode ambulance ws ticket error: %w", err)
	}

	if err := s.redis.Set(ctx, key, val, 30*time.Second).Err(); err != nil {
		return nil, fmt.Errorf("store ambulance ws ticket error: %w", err)
	}
	return &AmbulanceWSTicketResponse{
		Ticket:           ticketToken,
		WSEndpoint:       "/ws/ambulance",
		ExpiresInSeconds: 30,
		Scope:            scope,
	}, nil
}

func (s *Service) resolveWSScope(ctx context.Context, sub authz.Subject, req *AmbulanceWSTicketRequest) (string, error) {
	var reqID *uuid.UUID
	if req != nil {
		reqID = req.RequestID
	}
	switch sub.Role {
	case "DISPATCHER", "ADMIN":
		if reqID == nil || *reqID == uuid.Nil {
			return "radar", nil
		}
		if _, _, _, err := s.repo.GetRequestByID(ctx, *reqID); err != nil {
			return "", err
		}
		return "request:" + reqID.String(), nil
	case "PATIENT", "AMBULANCE_DRIVER":
		if reqID == nil || *reqID == uuid.Nil {
			return "", fmt.Errorf("%w: request_id is required for this role", ErrValidation)
		}
		ambReq, _, driverID, err := s.repo.GetRequestByID(ctx, *reqID)
		if err != nil {
			return "", err
		}
		if err := authorizeRequestRead(sub, ambReq, driverID); err != nil {
			return "", err
		}
		return "request:" + reqID.String(), nil
	default:
		return "", authz.ErrAccessDenied
	}
}

func (s *Service) ValidateAndConsumeWSTicket(ctx context.Context, token string) (wsTicket, error) {
	if s.redis == nil || !wsTicketHexRegex.MatchString(token) {
		return wsTicket{}, ErrInvalidWSTicket
	}
	key := "ticket:ws:ambulance:" + token
	val, err := s.redis.GetDel(ctx, key).Bytes()
	if err != nil {
		return wsTicket{}, ErrInvalidWSTicket
	}
	var ticket wsTicket
	if err := json.Unmarshal(val, &ticket); err != nil || ticket.Role == "" || ticket.Scope == "" {
		return wsTicket{}, ErrInvalidWSTicket
	}
	if _, err := uuid.Parse(ticket.Session.UserID); err != nil {
		return wsTicket{}, ErrInvalidWSTicket
	}
	revoked, err := sessionstate.New(s.redis).IsSessionRevoked(ctx, ticket.Session)
	if err != nil || revoked {
		return wsTicket{}, ErrInvalidWSTicket
	}
	return ticket, nil
}

func isValidCoordinate(lat, lon float64) bool {
	if math.IsNaN(lat) || math.IsInf(lat, 0) || math.IsNaN(lon) || math.IsInf(lon, 0) {
		return false
	}
	return lat >= -90 && lat <= 90 && lon >= -180 && lon <= 180
}

func authorizeRequestRead(sub authz.Subject, req *Request, driverID *uuid.UUID) error {
	switch sub.Role {
	case "ADMIN", "DISPATCHER":
		return nil
	case "PATIENT":
		if req.PatientID == sub.UserID {
			return nil
		}
		return authz.ErrAccessDenied
	case "AMBULANCE_DRIVER":
		if driverID != nil && *driverID == sub.UserID {
			return nil
		}
		return authz.ErrAccessDenied
	default:
		return authz.ErrAccessDenied
	}
}

func normalizePagination(page, limit int) (int, int) {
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
