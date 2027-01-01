package reporting

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/bridge-care/backend/internal/platform/adminhttp"
	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/platform/response"
)

func (h *Handler) RegisterAdminRoutes(r chi.Router, authMiddleware func(http.Handler) http.Handler) {
	r.Group(func(r chi.Router) {
		r.Use(authMiddleware, middleware.RequireRole("ADMIN"))
		r.Get("/api/v1/admin/metrics", h.adminGetMetrics)
		r.Get("/api/v1/admin/audit-logs", h.adminListAuditLogs)
	})
}
func (h *Handler) adminGetMetrics(w http.ResponseWriter, r *http.Request) {
	metrics, err := h.service.GetMetrics(r.Context())
	if err != nil {
		handleAdminError(w, err)
		return
	}
	response.Success(w, http.StatusOK, "Operational metrics retrieved", metrics)
}

func (h *Handler) adminListAuditLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := response.ClampCursorLimit(adminhttp.PositiveInt(q.Get("limit"), 20))
	records, nextCursor, hasMore, err := h.service.ListAuditLogs(r.Context(), AuditLogFilter{
		Action:     q.Get("action"),
		EntityType: q.Get("entity_type"),
		Cursor:     q.Get("cursor"),
		Limit:      limit,
	})
	if err != nil {
		handleAdminError(w, err)
		return
	}
	response.SuccessCursor(w, http.StatusOK, "Audit logs retrieved", records, limit, nextCursor, hasMore)
}

func handleAdminError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, response.ErrInvalidCursor):
		response.Error(w, 400, "INVALID_CURSOR", err.Error(), nil)
	default:
		response.Error(w, 500, "INTERNAL_ERROR", "Internal admin operation failure", nil)
	}
}
