package booking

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
		r.Get("/api/v1/admin/services", h.adminListServices)
		r.Post("/api/v1/admin/services", h.adminCreateService)
		r.Put("/api/v1/admin/services/{id}", h.adminUpdateService)
		r.Delete("/api/v1/admin/services/{id}", h.adminDeactivateService)
	})
}
func (h *Handler) adminListServices(w http.ResponseWriter, r *http.Request) {
	items, err := h.service.ListAdminServices(r.Context())
	if err != nil {
		handleAdminError(w, err)
		return
	}
	response.Success(w, http.StatusOK, "Service catalog retrieved", items)
}

func (h *Handler) adminCreateService(w http.ResponseWriter, r *http.Request) {
	var req UpsertServiceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid JSON body", nil)
		return
	}
	item, err := h.service.CreateService(r.Context(), adminhttp.ActorFromRequest(r), &req)
	if err != nil {
		handleAdminError(w, err)
		return
	}
	response.Success(w, http.StatusCreated, "Service catalog entry created", item)
}

func (h *Handler) adminUpdateService(w http.ResponseWriter, r *http.Request) {
	id, ok := adminhttp.ParseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	var req UpsertServiceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid JSON body", nil)
		return
	}
	item, err := h.service.UpdateService(r.Context(), id, adminhttp.ActorFromRequest(r), &req)
	if err != nil {
		handleAdminError(w, err)
		return
	}
	response.Success(w, http.StatusOK, "Service catalog entry saved", item)
}

func (h *Handler) adminDeactivateService(w http.ResponseWriter, r *http.Request) {
	id, ok := adminhttp.ParseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	item, err := h.service.DeactivateService(r.Context(), id, adminhttp.ActorFromRequest(r))
	if err != nil {
		handleAdminError(w, err)
		return
	}
	response.Success(w, http.StatusOK, "Service catalog entry deactivated", item)
}

func handleAdminError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errAdminServiceNotFound):
		response.Error(w, 404, "NOT_FOUND", err.Error(), nil)
	case errors.Is(err, ErrServiceConflict):
		response.Error(w, 409, "CONFLICT", err.Error(), nil)
	case errors.Is(err, errAdminValidation):
		response.Error(w, 422, "VALIDATION_ERROR", err.Error(), nil)
	default:
		response.Error(w, 500, "INTERNAL_ERROR", "Internal admin operation failure", nil)
	}
}
