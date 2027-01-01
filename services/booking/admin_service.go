package booking

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/audit"
)

func (s *Service) ListAdminServices(ctx context.Context) ([]ServiceCatalog, error) {
	return s.repo.ListAdminServices(ctx)
}

func (s *Service) CreateService(ctx context.Context, actor audit.Actor, req *UpsertServiceRequest) (*ServiceCatalog, error) {
	if err := validateServicePayload(req); err != nil {
		return nil, err
	}
	item, err := s.repo.CreateService(ctx, req)
	if err != nil {
		return nil, err
	}
	actor.Record(ctx, s.audit, "SERVICE_CREATED", "SERVICE_CATALOG", item.ID.String(), map[string]any{"base_rate": item.BaseRate})
	return item, nil
}

func (s *Service) UpdateService(ctx context.Context, id uuid.UUID, actor audit.Actor, req *UpsertServiceRequest) (*ServiceCatalog, error) {
	if err := validateServicePayload(req); err != nil {
		return nil, err
	}
	item, err := s.repo.UpdateService(ctx, id, req)
	if err != nil {
		return nil, err
	}
	actor.Record(ctx, s.audit, "SERVICE_UPDATED", "SERVICE_CATALOG", item.ID.String(), map[string]any{"base_rate": item.BaseRate, "is_active": item.IsActive})
	return item, nil
}

func (s *Service) DeactivateService(ctx context.Context, id uuid.UUID, actor audit.Actor) (*ServiceCatalog, error) {
	item, err := s.repo.DeactivateService(ctx, id)
	if err != nil {
		return nil, err
	}
	actor.Record(ctx, s.audit, "SERVICE_DEACTIVATED", "SERVICE_CATALOG", item.ID.String(), map[string]any{"is_active": false})
	return item, nil
}

func validateServicePayload(req *UpsertServiceRequest) error {
	if strings.TrimSpace(req.ServiceName) == "" || strings.TrimSpace(req.Category) == "" {
		return fmt.Errorf("%w: service_name and category are required", errAdminValidation)
	}
	if !req.BaseRate.IsPositive() || !req.BaseRate.Equal(req.BaseRate.Round(0)) {
		return fmt.Errorf("%w: base_rate must be a positive whole number of rupiah", errAdminValidation)
	}
	return nil
}
