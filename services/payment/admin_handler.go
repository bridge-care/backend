package payment

import (
	"encoding/json"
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
		r.Get("/api/v1/admin/ledger-entries", h.adminListLedgerEntries)
		r.Post("/api/v1/admin/refunds", h.adminProcessRefund)
	})
}
func (h *Handler) adminListLedgerEntries(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := response.ClampCursorLimit(adminhttp.PositiveInt(q.Get("limit"), 20))
	items, nextCursor, hasMore, err := h.service.ListLedgerEntries(r.Context(), LedgerFilter{
		OrderID:   q.Get("order_id"),
		EntryType: q.Get("entry_type"),
		Cursor:    q.Get("cursor"),
		Limit:     limit,
	})
	if err != nil {
		handleAdminError(w, err)
		return
	}
	response.SuccessCursor(w, http.StatusOK, "Financial ledger entries retrieved", items, limit, nextCursor, hasMore)
}

func (h *Handler) adminProcessRefund(w http.ResponseWriter, r *http.Request) {
	var req ProcessRefundRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid JSON body", nil)
		return
	}
	res, err := h.service.ProcessRefund(r.Context(), adminhttp.ActorFromRequest(r), &req)
	if err != nil {
		handleAdminError(w, err)
		return
	}
	response.Success(w, http.StatusOK, "Manual refund completed", res)
}

func handleAdminError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrRefundNotFound):
		response.Error(w, 404, "NOT_FOUND", err.Error(), nil)
	case errors.Is(err, ErrRefundNotEligible):
		response.Error(w, 409, "CONFLICT", err.Error(), nil)
	case errors.Is(err, response.ErrInvalidCursor):
		response.Error(w, 400, "INVALID_CURSOR", err.Error(), nil)
	case errors.Is(err, errAdminValidation):
		response.Error(w, 422, "VALIDATION_ERROR", err.Error(), nil)
	default:
		response.Error(w, 500, "INTERNAL_ERROR", "Internal admin operation failure", nil)
	}
}
