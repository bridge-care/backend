package admin

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/platform/response"
)

type Handler struct {
	service *Service
}

func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}

func (h *Handler) RegisterRoutes(r chi.Router, authMiddleware func(http.Handler) http.Handler) {
	r.Route("/api/v1/admin", func(r chi.Router) {
		r.Use(authMiddleware, middleware.RequireRole("ADMIN"))
		r.Get("/providers", h.ListProviders)
		r.Patch("/providers/{id}/verify", h.VerifyProvider)
		r.Get("/services", h.ListServices)
		r.Post("/services", h.CreateService)
		r.Put("/services/{id}", h.UpdateService)
		r.Delete("/services/{id}", h.DeactivateService)
		r.Get("/fleets", h.ListFleets)
		r.Post("/fleets", h.CreateFleet)
		r.Put("/fleets/{id}", h.UpdateFleet)
		r.Delete("/fleets/{id}", h.DeactivateFleet)
		r.Get("/ledger-entries", h.ListLedgerEntries)
		r.Post("/refunds", h.ProcessRefund)
		r.Get("/metrics", h.GetMetrics)
		r.Get("/audit-logs", h.ListAuditLogs)
	})
}

func (h *Handler) ListProviders(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	filter := ProviderFilter{
		VerificationStatus: q.Get("verification_status"),
		Role:               q.Get("role"),
		Page:               parsePositiveInt(q.Get("page"), 1),
		Limit:              parsePositiveInt(q.Get("limit"), 20),
	}
	items, total, err := h.service.ListProviders(r.Context(), filter)
	if err != nil {
		handleAdminError(w, err)
		return
	}
	response.SuccessPaginated(w, http.StatusOK, "Healthcare providers retrieved", items, filter.Page, filter.Limit, total)
}

func (h *Handler) VerifyProvider(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	var req VerifyProviderRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid JSON body", nil)
		return
	}
	item, err := h.service.VerifyProvider(r.Context(), id, actorFromRequest(r), &req)
	if err != nil {
		handleAdminError(w, err)
		return
	}
	response.Success(w, http.StatusOK, "Provider verification status recorded", item)
}

func (h *Handler) ListServices(w http.ResponseWriter, r *http.Request) {
	items, err := h.service.ListServices(r.Context())
	if err != nil {
		handleAdminError(w, err)
		return
	}
	response.Success(w, http.StatusOK, "Service catalog retrieved", items)
}

func (h *Handler) CreateService(w http.ResponseWriter, r *http.Request) {
	var req UpsertServiceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid JSON body", nil)
		return
	}
	item, err := h.service.CreateService(r.Context(), actorFromRequest(r), &req)
	if err != nil {
		handleAdminError(w, err)
		return
	}
	response.Success(w, http.StatusCreated, "Service catalog entry created", item)
}

func (h *Handler) UpdateService(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	var req UpsertServiceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid JSON body", nil)
		return
	}
	item, err := h.service.UpdateService(r.Context(), id, actorFromRequest(r), &req)
	if err != nil {
		handleAdminError(w, err)
		return
	}
	response.Success(w, http.StatusOK, "Service catalog entry saved", item)
}

func (h *Handler) DeactivateService(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	item, err := h.service.DeactivateService(r.Context(), id, actorFromRequest(r))
	if err != nil {
		handleAdminError(w, err)
		return
	}
	response.Success(w, http.StatusOK, "Service catalog entry deactivated", item)
}

func (h *Handler) ListFleets(w http.ResponseWriter, r *http.Request) {
	items, err := h.service.ListFleets(r.Context())
	if err != nil {
		handleAdminError(w, err)
		return
	}
	response.Success(w, http.StatusOK, "Ambulance fleets retrieved", items)
}

func (h *Handler) CreateFleet(w http.ResponseWriter, r *http.Request) {
	var req CreateFleetRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid JSON body", nil)
		return
	}
	item, err := h.service.CreateFleet(r.Context(), actorFromRequest(r), &req)
	if err != nil {
		handleAdminError(w, err)
		return
	}
	response.Success(w, http.StatusCreated, "Ambulance fleet created", item)
}

func (h *Handler) UpdateFleet(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	var req UpdateFleetRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid JSON body", nil)
		return
	}
	item, err := h.service.UpdateFleet(r.Context(), id, actorFromRequest(r), &req)
	if err != nil {
		handleAdminError(w, err)
		return
	}
	response.Success(w, http.StatusOK, "Ambulance fleet saved", item)
}

func (h *Handler) DeactivateFleet(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	item, err := h.service.DeactivateFleet(r.Context(), id, actorFromRequest(r))
	if err != nil {
		handleAdminError(w, err)
		return
	}
	response.Success(w, http.StatusOK, "Ambulance fleet deactivated", item)
}

func actorFromRequest(r *http.Request) Actor {
	claims, ok := middleware.GetUserClaims(r.Context())
	if !ok {
		return Actor{Role: "ADMIN", IPAddress: r.RemoteAddr, UserAgent: r.UserAgent()}
	}
	uid, _ := uuid.Parse(claims.UserID)
	name := claims.Email
	if name == "" {
		name = claims.UserID
	}
	return Actor{
		UserID:    uid,
		Name:      name,
		Role:      claims.Role,
		IPAddress: r.RemoteAddr,
		UserAgent: r.UserAgent(),
	}
}

func parseUUIDParam(w http.ResponseWriter, r *http.Request, name string) (uuid.UUID, bool) {
	id, err := uuid.Parse(chi.URLParam(r, name))
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_UUID", "Invalid identifier format", nil)
		return uuid.Nil, false
	}
	return id, true
}

func parsePositiveInt(raw string, fallback int) int {
	val, err := strconv.Atoi(raw)
	if err != nil || val <= 0 {
		return fallback
	}
	return val
}

func handleAdminError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrProviderNotFound), errors.Is(err, ErrServiceNotFound), errors.Is(err, ErrFleetNotFound), errors.Is(err, ErrRefundNotFound):
		response.Error(w, http.StatusNotFound, "NOT_FOUND", err.Error(), nil)
	case errors.Is(err, ErrServiceConflict), errors.Is(err, ErrFleetConflict), errors.Is(err, ErrFleetBusy), errors.Is(err, ErrRefundNotEligible):
		response.Error(w, http.StatusConflict, "CONFLICT", err.Error(), nil)
	case errors.Is(err, ErrInvalidCursor):
		response.Error(w, http.StatusBadRequest, "INVALID_CURSOR", err.Error(), nil)
	case errors.Is(err, ErrValidation), errors.Is(err, ErrDriverInvalid):
		response.Error(w, http.StatusUnprocessableEntity, "VALIDATION_ERROR", err.Error(), nil)
	default:
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Internal admin operation failure", nil)
	}
}
