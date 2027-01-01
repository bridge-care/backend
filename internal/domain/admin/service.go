package admin

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/domain/payment"
	"github.com/bridge-care/backend/internal/platform/audit"
)

type TokenRevoker interface {
	RevokeUserTokensBefore(ctx context.Context, userID string, ttl time.Duration) error
}

type Refunder interface {
	Refund(context.Context, string, string) (*payment.RefundReceipt, error)
}

type Service struct {
	refunder     Refunder
	repo         *Repository
	audit        audit.Logger
	tokenRevoker TokenRevoker
	revokeTTL    time.Duration
}

func NewService(repo *Repository, auditLogger audit.Logger) *Service {
	return &Service{repo: repo, audit: auditLogger, revokeTTL: 7 * 24 * time.Hour}
}

func (s *Service) SetRefunder(refunder Refunder) {
	s.refunder = refunder
}

func (s *Service) SetTokenRevoker(revoker TokenRevoker, ttl time.Duration) {
	s.tokenRevoker = revoker
	if ttl > 0 {
		s.revokeTTL = ttl
	}
}

func (s *Service) record(actor Actor, action, desc, entityType, entityID string, changes map[string]any) {
	if s.audit == nil {
		return
	}
	var uid *uuid.UUID
	if actor.UserID != uuid.Nil {
		u := actor.UserID
		uid = &u
	}
	s.audit.RecordAsync(audit.Entry{
		UserID:      uid,
		ActorName:   actor.Name,
		UserRole:    actor.Role,
		Action:      action,
		Description: desc,
		EntityType:  entityType,
		EntityID:    entityID,
		Changes:     changes,
		IPAddress:   actor.IPAddress,
		UserAgent:   actor.UserAgent,
	})
}

func (s *Service) ListProviders(ctx context.Context, f ProviderFilter) ([]ProviderItem, int64, error) {
	if f.Page <= 0 {
		f.Page = 1
	}
	if f.Limit <= 0 || f.Limit > 100 {
		f.Limit = 20
	}
	return s.repo.ListProviders(ctx, f)
}

func (s *Service) VerifyProvider(ctx context.Context, id uuid.UUID, actor Actor, req *VerifyProviderRequest) (*ProviderItem, error) {
	status := strings.ToUpper(strings.TrimSpace(req.Status))
	if status != "VERIFIED" && status != "REJECTED" {
		return nil, fmt.Errorf("%w: status must be VERIFIED or REJECTED", ErrValidation)
	}
	var cleanReason *string
	if status == "REJECTED" {
		if req.RejectionReason == nil || strings.TrimSpace(*req.RejectionReason) == "" {
			return nil, fmt.Errorf("%w: rejection_reason is required when rejecting provider", ErrValidation)
		}
		trimmed := strings.TrimSpace(*req.RejectionReason)
		cleanReason = &trimmed
	}

	item, err := s.repo.VerifyProvider(ctx, id, status, cleanReason)
	if err != nil {
		return nil, err
	}
	if status == "VERIFIED" {
		s.record(actor, "PROVIDER_VERIFIED", audit.FormatNakesVerified(actor.Name, item.FullName, item.Role), "HEALTHCARE_PROVIDER", item.ID.String(), map[string]any{"verification_status": status})
	} else {
		if s.tokenRevoker != nil {
			if err := s.tokenRevoker.RevokeUserTokensBefore(ctx, item.UserID.String(), s.revokeTTL); err != nil {
				return nil, fmt.Errorf("revoke rejected provider session error: %w", err)
			}
		}
		s.record(actor, "PROVIDER_REJECTED", audit.FormatProviderRejected(actor.Name, item.FullName, *cleanReason), "HEALTHCARE_PROVIDER", item.ID.String(), map[string]any{"verification_status": status, "reason": *cleanReason})
	}
	return item, nil
}

func (s *Service) ListServices(ctx context.Context) ([]ServiceCatalogItem, error) {
	return s.repo.ListServices(ctx)
}

func (s *Service) CreateService(ctx context.Context, actor Actor, req *UpsertServiceRequest) (*ServiceCatalogItem, error) {
	if err := validateServicePayload(req); err != nil {
		return nil, err
	}
	item, err := s.repo.CreateService(ctx, req)
	if err != nil {
		return nil, err
	}
	s.record(actor, "SERVICE_CREATED", audit.FormatServiceMutated(actor.Name, "menambahkan", item.ServiceName), "SERVICE_CATALOG", item.ID.String(), map[string]any{"base_rate": item.BaseRate})
	return item, nil
}

func (s *Service) UpdateService(ctx context.Context, id uuid.UUID, actor Actor, req *UpsertServiceRequest) (*ServiceCatalogItem, error) {
	if err := validateServicePayload(req); err != nil {
		return nil, err
	}
	item, err := s.repo.UpdateService(ctx, id, req)
	if err != nil {
		return nil, err
	}
	s.record(actor, "SERVICE_UPDATED", audit.FormatServiceMutated(actor.Name, "mengubah", item.ServiceName), "SERVICE_CATALOG", item.ID.String(), map[string]any{"base_rate": item.BaseRate, "is_active": item.IsActive})
	return item, nil
}

func (s *Service) DeactivateService(ctx context.Context, id uuid.UUID, actor Actor) (*ServiceCatalogItem, error) {
	item, err := s.repo.DeactivateService(ctx, id)
	if err != nil {
		return nil, err
	}
	s.record(actor, "SERVICE_DEACTIVATED", audit.FormatServiceMutated(actor.Name, "menonaktifkan", item.ServiceName), "SERVICE_CATALOG", item.ID.String(), map[string]any{"is_active": false})
	return item, nil
}

func (s *Service) ListFleets(ctx context.Context) ([]FleetItem, error) {
	return s.repo.ListFleets(ctx)
}

func (s *Service) CreateFleet(ctx context.Context, actor Actor, req *CreateFleetRequest) (*FleetItem, error) {
	if strings.TrimSpace(req.VehiclePlateNumber) == "" || strings.TrimSpace(req.ModelName) == "" {
		return nil, fmt.Errorf("%w: vehicle_plate_number and model_name are required", ErrValidation)
	}
	driverID, err := uuid.Parse(strings.TrimSpace(req.DriverID))
	if err != nil {
		return nil, ErrDriverInvalid
	}
	req.OperationalStatus = normalizeInitialFleetStatus(req.OperationalStatus)
	if !isMutableFleetStatus(req.OperationalStatus) {
		return nil, fmt.Errorf("%w: invalid operational_status", ErrValidation)
	}

	item, err := s.repo.CreateFleet(ctx, driverID, req)
	if err != nil {
		return nil, err
	}
	s.record(actor, "FLEET_CREATED", audit.FormatFleetMutated(actor.Name, "mendaftarkan", item.VehiclePlateNumber), "AMBULANCE_FLEET", item.ID.String(), map[string]any{"driver_id": item.DriverID})
	return item, nil
}

func (s *Service) UpdateFleet(ctx context.Context, id uuid.UUID, actor Actor, req *UpdateFleetRequest) (*FleetItem, error) {
	if req.OperationalStatus != nil {
		norm := strings.ToUpper(strings.TrimSpace(*req.OperationalStatus))
		if !isMutableFleetStatus(norm) {
			return nil, fmt.Errorf("%w: invalid operational_status", ErrValidation)
		}
		req.OperationalStatus = &norm
	}
	var newDriverID *uuid.UUID
	if req.DriverID != nil {
		parsed, err := uuid.Parse(strings.TrimSpace(*req.DriverID))
		if err != nil {
			return nil, ErrDriverInvalid
		}
		newDriverID = &parsed
	}

	item, err := s.repo.UpdateFleet(ctx, id, newDriverID, req)
	if err != nil {
		return nil, err
	}
	s.record(actor, "FLEET_UPDATED", audit.FormatFleetMutated(actor.Name, "mengubah", item.VehiclePlateNumber), "AMBULANCE_FLEET", item.ID.String(), map[string]any{"status": item.OperationalStatus, "is_active": item.IsActive})
	return item, nil
}

func (s *Service) DeactivateFleet(ctx context.Context, id uuid.UUID, actor Actor) (*FleetItem, error) {
	item, err := s.repo.DeactivateFleet(ctx, id)
	if err != nil {
		return nil, err
	}
	s.record(actor, "FLEET_DEACTIVATED", audit.FormatFleetMutated(actor.Name, "menonaktifkan", item.VehiclePlateNumber), "AMBULANCE_FLEET", item.ID.String(), map[string]any{"is_active": false})
	return item, nil
}

func validateServicePayload(req *UpsertServiceRequest) error {
	if strings.TrimSpace(req.ServiceName) == "" || strings.TrimSpace(req.Category) == "" {
		return fmt.Errorf("%w: service_name and category are required", ErrValidation)
	}
	if !req.BaseRate.IsPositive() || !req.BaseRate.Equal(req.BaseRate.Round(0)) {
		return fmt.Errorf("%w: base_rate must be a positive whole number of rupiah", ErrValidation)
	}
	return nil
}

func normalizeInitialFleetStatus(raw string) string {
	trimmed := strings.ToUpper(strings.TrimSpace(raw))
	if trimmed == "" {
		return "AVAILABLE"
	}
	return trimmed
}

func isMutableFleetStatus(status string) bool {
	return status == "AVAILABLE" || status == "MAINTENANCE" || status == "OFF_DUTY"
}
