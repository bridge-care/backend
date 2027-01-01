package ambulance

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/audit"
)

func (s *Service) ListAdminFleets(ctx context.Context) ([]FleetItem, error) {
	return s.repo.ListAdminFleets(ctx)
}

func (s *Service) CreateFleet(ctx context.Context, actor audit.Actor, req *CreateFleetRequest) (*FleetItem, error) {
	if strings.TrimSpace(req.VehiclePlateNumber) == "" || strings.TrimSpace(req.ModelName) == "" {
		return nil, fmt.Errorf("%w: vehicle_plate_number and model_name are required", errAdminValidation)
	}
	driverID, err := uuid.Parse(strings.TrimSpace(req.DriverID))
	if err != nil {
		return nil, ErrDriverInvalid
	}
	req.OperationalStatus = normalizeInitialFleetStatus(req.OperationalStatus)
	if !isMutableFleetStatus(req.OperationalStatus) {
		return nil, fmt.Errorf("%w: invalid operational_status", errAdminValidation)
	}

	return s.repo.CreateFleet(ctx, actor, driverID, req)
}

func (s *Service) UpdateFleet(ctx context.Context, id uuid.UUID, actor audit.Actor, req *UpdateFleetRequest) (*FleetItem, error) {
	if req.OperationalStatus != nil {
		norm := strings.ToUpper(strings.TrimSpace(*req.OperationalStatus))
		if !isMutableFleetStatus(norm) {
			return nil, fmt.Errorf("%w: invalid operational_status", errAdminValidation)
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

	return s.repo.UpdateFleet(ctx, actor, id, newDriverID, req)
}

func (s *Service) DeactivateFleet(ctx context.Context, id uuid.UUID, actor audit.Actor) (*FleetItem, error) {
	return s.repo.DeactivateFleet(ctx, actor, id)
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
