package auth

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/audit"
)

func (s *Service) ListProviders(ctx context.Context, f ProviderFilter) ([]ProviderItem, int64, error) {
	if f.Page <= 0 {
		f.Page = 1
	}
	if f.Limit <= 0 || f.Limit > 100 {
		f.Limit = 20
	}
	return s.repo.ListProviders(ctx, f)
}

func (s *Service) VerifyProvider(ctx context.Context, id uuid.UUID, actor audit.Actor, req *VerifyProviderRequest) (*ProviderItem, error) {
	status := strings.ToUpper(strings.TrimSpace(req.Status))
	if status != "VERIFIED" && status != "REJECTED" {
		return nil, fmt.Errorf("%w: status must be VERIFIED or REJECTED", errAdminValidation)
	}
	var cleanReason *string
	if status == "REJECTED" {
		if req.RejectionReason == nil || strings.TrimSpace(*req.RejectionReason) == "" {
			return nil, fmt.Errorf("%w: rejection_reason is required when rejecting provider", errAdminValidation)
		}
		trimmed := strings.TrimSpace(*req.RejectionReason)
		cleanReason = &trimmed
	}

	action := "PROVIDER_VERIFIED"
	changes := map[string]any{"verification_status": status}
	if cleanReason != nil {
		action = "PROVIDER_REJECTED"
		changes["reason"] = *cleanReason
	}
	item, err := s.repo.VerifyProvider(ctx, id, status, cleanReason, actor.Entry(action, "HEALTHCARE_PROVIDER", id.String(), changes))
	if err != nil {
		return nil, err
	}
	if status == "REJECTED" {
		if err := s.RevokeUserTokensBefore(ctx, item.UserID.String(), time.Duration(s.config.RefreshTokenExpiryDays)*24*time.Hour); err != nil {
			return nil, fmt.Errorf("revoke rejected provider session error: %w", err)
		}
	}
	return item, nil
}
