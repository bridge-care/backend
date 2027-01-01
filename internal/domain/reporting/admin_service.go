package reporting

import (
	"context"
	"strings"

	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/platform/response"
)

type Service struct{ repo *Repository }

func NewService(repo *Repository) *Service { return &Service{repo: repo} }

type Handler struct{ service *Service }

func NewHandler(s *Service) *Handler { return &Handler{service: s} }
func (s *Service) GetMetrics(ctx context.Context) (*OperationalMetrics, error) {
	return s.repo.GetOperationalMetrics(ctx)
}

func (s *Service) ListAuditLogs(ctx context.Context, f AuditLogFilter) ([]audit.Record, string, bool, error) {
	cursorTime, cursorID, err := response.DecodeCursor(f.Cursor)
	if err != nil {
		return nil, "", false, err
	}
	limit := response.ClampCursorLimit(f.Limit)
	records, hasMore, err := s.repo.ListCursor(ctx, audit.CursorFilter{
		Action:     strings.TrimSpace(f.Action),
		EntityType: strings.TrimSpace(f.EntityType),
		CursorTime: cursorTime,
		CursorID:   cursorID,
		Limit:      limit,
	})
	if err != nil {
		return nil, "", false, err
	}
	nextCursor := ""
	if hasMore && len(records) > 0 {
		last := records[len(records)-1]
		nextCursor = response.EncodeCursor(last.CreatedAt, last.ID)
	}
	return records, nextCursor, hasMore, nil
}
