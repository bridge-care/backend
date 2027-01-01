package auth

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
		r.Get("/api/v1/admin/providers", h.adminListProviders)
		r.Patch("/api/v1/admin/providers/{id}/verify", h.adminVerifyProvider)
	})
}
func (h *Handler) adminListProviders(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	filter := ProviderFilter{
		VerificationStatus: q.Get("verification_status"),
		Role:               q.Get("role"),
		Page:               adminhttp.PositiveInt(q.Get("page"), 1),
		Limit:              adminhttp.PositiveInt(q.Get("limit"), 20),
	}
	items, total, err := h.service.ListProviders(r.Context(), filter)
	if err != nil {
		handleAdminError(w, err)
		return
	}
	response.SuccessPaginated(w, http.StatusOK, "Healthcare providers retrieved", items, filter.Page, filter.Limit, total)
}

func (h *Handler) adminVerifyProvider(w http.ResponseWriter, r *http.Request) {
	id, ok := adminhttp.ParseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	var req VerifyProviderRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid JSON body", nil)
		return
	}
	item, err := h.service.VerifyProvider(r.Context(), id, adminhttp.ActorFromRequest(r), &req)
	if err != nil {
		handleAdminError(w, err)
		return
	}
	response.Success(w, http.StatusOK, "Provider verification status recorded", item)
}

func handleAdminError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrProviderNotFound):
		response.Error(w, 404, "NOT_FOUND", err.Error(), nil)
	case errors.Is(err, errAdminValidation):
		response.Error(w, 422, "VALIDATION_ERROR", err.Error(), nil)
	default:
		response.Error(w, 500, "INTERNAL_ERROR", "Internal admin operation failure", nil)
	}
}
