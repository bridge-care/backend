package ambulance

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/bridge-care/backend/internal/platform/adminhttp"
	"github.com/bridge-care/backend/internal/platform/identitycopy"
	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/platform/response"
)

func (h *Handler) RegisterAdminRoutes(r chi.Router, authMiddleware func(http.Handler) http.Handler) {
	r.Group(func(r chi.Router) {
		r.Use(authMiddleware, middleware.RequireRole("ADMIN"))
		r.Get("/api/v1/admin/fleets", h.adminListFleets)
		r.Post("/api/v1/admin/fleets", h.adminCreateFleet)
		r.Put("/api/v1/admin/fleets/{id}", h.adminUpdateFleet)
		r.Delete("/api/v1/admin/fleets/{id}", h.adminDeactivateFleet)
	})
}
func (h *Handler) adminListFleets(w http.ResponseWriter, r *http.Request) {
	items, err := h.service.ListAdminFleets(r.Context())
	if err != nil {
		handleAdminError(w, err)
		return
	}
	response.Success(w, http.StatusOK, "Ambulance fleets retrieved", items)
}

func (h *Handler) adminCreateFleet(w http.ResponseWriter, r *http.Request) {
	var req CreateFleetRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid JSON body", nil)
		return
	}
	item, err := h.service.CreateFleet(r.Context(), adminhttp.ActorFromRequest(r), &req)
	if err != nil {
		handleAdminError(w, err)
		return
	}
	response.Success(w, http.StatusCreated, "Ambulance fleet created", item)
}

func (h *Handler) adminUpdateFleet(w http.ResponseWriter, r *http.Request) {
	id, ok := adminhttp.ParseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	var req UpdateFleetRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid JSON body", nil)
		return
	}
	item, err := h.service.UpdateFleet(r.Context(), id, adminhttp.ActorFromRequest(r), &req)
	if err != nil {
		handleAdminError(w, err)
		return
	}
	response.Success(w, http.StatusOK, "Ambulance fleet saved", item)
}

func (h *Handler) adminDeactivateFleet(w http.ResponseWriter, r *http.Request) {
	id, ok := adminhttp.ParseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	item, err := h.service.DeactivateFleet(r.Context(), id, adminhttp.ActorFromRequest(r))
	if err != nil {
		handleAdminError(w, err)
		return
	}
	response.Success(w, http.StatusOK, "Ambulance fleet deactivated", item)
}

func handleAdminError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrFleetNotFound):
		response.Error(w, 404, "NOT_FOUND", err.Error(), nil)
	case errors.Is(err, ErrFleetBusy), errors.Is(err, ErrFleetConflict):
		response.Error(w, 409, "CONFLICT", err.Error(), nil)
	case errors.Is(err, identitycopy.ErrNotReady):
		response.Error(w, 503, "SERVICE_UNAVAILABLE", "Identity data is temporarily unavailable", nil)
	case errors.Is(err, errAdminValidation), errors.Is(err, ErrDriverInvalid):
		response.Error(w, 422, "VALIDATION_ERROR", err.Error(), nil)
	default:
		response.Error(w, 500, "INTERNAL_ERROR", "Internal admin operation failure", nil)
	}
}
