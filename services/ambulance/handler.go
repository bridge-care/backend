package ambulance

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/authz"
	"github.com/bridge-care/backend/internal/platform/identitycopy"
	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/platform/response"
	"github.com/bridge-care/backend/internal/platform/sessionstate"
)

type Handler struct {
	service *Service
	hub     *Hub
}

func NewHandler(service *Service, hub *Hub) *Handler {
	return &Handler{
		service: service,
		hub:     hub,
	}
}

func (h *Handler) RegisterRoutes(r chi.Router, authMiddleware func(http.Handler) http.Handler) {
	if h.hub != nil {
		r.Get("/ws/ambulance", h.hub.ServeWS)
	}

	r.Group(func(r chi.Router) {
		r.Use(authMiddleware)
		r.Post("/api/v1/ambulance/requests", h.CreateRequest)
		r.Get("/api/v1/ambulance/requests", h.ListRequests)
		r.Get("/api/v1/ambulance/requests/{id}", h.GetRequest)
		r.Patch("/api/v1/ambulance/requests/{id}/status", h.UpdateStatus)
		r.Get("/api/v1/ambulance/fleets", h.ListFleets)
		r.Post("/api/v1/ambulance/driver/location", h.SubmitDriverLocation)
		r.Post("/api/v1/ambulance/ws-ticket", h.GenerateWSTicket)
	})
}

func (h *Handler) CreateRequest(w http.ResponseWriter, r *http.Request) {
	sub, ok := subjectFromRequest(w, r)
	if !ok {
		return
	}
	if sub.Role != "PATIENT" && sub.Role != "ADMIN" {
		response.Error(w, http.StatusForbidden, "FORBIDDEN", "Only PATIENT or ADMIN can request ambulance dispatch", nil)
		return
	}
	var req CreateAmbulanceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid request body", nil)
		return
	}
	res, err := h.service.CreateRequest(r.Context(), sub.UserID, &req)
	if err != nil {
		handleAmbulanceError(w, err)
		return
	}
	response.Success(w, http.StatusCreated, "Ambulance request dispatched", res)
}

func (h *Handler) ListFleets(w http.ResponseWriter, r *http.Request) {
	sub, ok := subjectFromRequest(w, r)
	if !ok {
		return
	}
	fleets, err := h.service.ListFleets(r.Context(), sub)
	if err != nil {
		handleAmbulanceError(w, err)
		return
	}
	response.Success(w, http.StatusOK, "Ambulance fleets retrieved successfully", fleets)
}

func (h *Handler) ListRequests(w http.ResponseWriter, r *http.Request) {
	sub, ok := subjectFromRequest(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	page, limit := parsePageLimit(q.Get("page"), q.Get("limit"))
	list, total, err := h.service.ListRequests(r.Context(), sub, q.Get("status"), page, limit)
	if err != nil {
		handleAmbulanceError(w, err)
		return
	}
	response.SuccessPaginated(w, http.StatusOK, "Ambulance requests retrieved successfully", list, page, limit, int64(total))
}

func (h *Handler) GetRequest(w http.ResponseWriter, r *http.Request) {
	sub, ok := subjectFromRequest(w, r)
	if !ok {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid request ID", nil)
		return
	}
	req, fleetDetails, err := h.service.GetRequestAuthorized(r.Context(), sub, id)
	if err != nil {
		handleAmbulanceError(w, err)
		return
	}
	response.Success(w, http.StatusOK, "Ambulance request details retrieved", map[string]any{
		"request_id":            req.ID,
		"request_code":          req.RequestCode,
		"status":                req.Status,
		"pickup_address":        req.PickupAddress,
		"pickup_latitude":       req.PickupLatitude,
		"pickup_longitude":      req.PickupLongitude,
		"destination_hospital":  req.DestinationHospitalName,
		"estimated_distance_km": req.EstimatedDistanceKM,
		"total_fare":            req.TotalFare,
		"fleet":                 fleetDetails,
		"created_at":            req.CreatedAt,
	})
}

func (h *Handler) SubmitDriverLocation(w http.ResponseWriter, r *http.Request) {
	sub, ok := subjectFromRequest(w, r)
	if !ok {
		return
	}
	var req DriverLocationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid request body", nil)
		return
	}
	recordedAt, err := h.service.SubmitDriverLocation(r.Context(), sub, req.Latitude, req.Longitude)
	if err != nil {
		handleAmbulanceError(w, err)
		return
	}
	response.Success(w, http.StatusOK, "Location telemetry recorded", map[string]any{
		"recorded":    true,
		"recorded_at": recordedAt,
	})
}

func (h *Handler) UpdateStatus(w http.ResponseWriter, r *http.Request) {
	sub, ok := subjectFromRequest(w, r)
	if !ok {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid request ID", nil)
		return
	}
	var req UpdateStatusRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid request body", nil)
		return
	}
	res, err := h.service.UpdateStatus(r.Context(), sub, id, req.Status)
	if err != nil {
		handleAmbulanceError(w, err)
		return
	}
	response.Success(w, http.StatusOK, "Status updated successfully", res)
}

func (h *Handler) GenerateWSTicket(w http.ResponseWriter, r *http.Request) {
	sub, ok := subjectFromRequest(w, r)
	if !ok {
		return
	}
	var req AmbulanceWSTicketRequest
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid request body", nil)
			return
		}
	}
	claims, _ := middleware.GetUserClaims(r.Context())
	res, err := h.service.GenerateWSTicket(r.Context(), sub, sessionstate.FromClaims(claims), &req)
	if err != nil {
		handleAmbulanceError(w, err)
		return
	}
	response.Success(w, http.StatusOK, "WebSocket ticket generated successfully", res)
}

func subjectFromRequest(w http.ResponseWriter, r *http.Request) (authz.Subject, bool) {
	claims, ok := middleware.GetUserClaims(r.Context())
	if !ok {
		response.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "Missing user authentication", nil)
		return authz.Subject{}, false
	}
	userID, err := uuid.Parse(claims.UserID)
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_USER_ID", "Invalid user ID format", nil)
		return authz.Subject{}, false
	}
	return authz.Subject{
		UserID:     userID,
		Role:       claims.Role,
		IsVerified: claims.IsVerified,
	}, true
}

func parsePageLimit(rawPage, rawLimit string) (int, int) {
	page, err := strconv.Atoi(rawPage)
	if err != nil || page < 1 {
		page = 1
	}
	limit, err := strconv.Atoi(rawLimit)
	if err != nil || limit < 1 {
		limit = 20
	}
	return page, limit
}

func handleAmbulanceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, identitycopy.ErrNotReady):
		response.Error(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Identity data is temporarily unavailable", nil)
	case errors.Is(err, ErrRequestNotFound), errors.Is(err, ErrFleetNotFound):
		response.Error(w, http.StatusNotFound, "NOT_FOUND", err.Error(), nil)
	case errors.Is(err, ErrActiveRequestExists):
		response.Error(w, http.StatusConflict, "ACTIVE_REQUEST_EXISTS", err.Error(), nil)
	case errors.Is(err, authz.ErrAccessDenied):
		response.Error(w, http.StatusForbidden, "FORBIDDEN", err.Error(), nil)
	case errors.Is(err, ErrOutOfServiceArea):
		response.Error(w, http.StatusUnprocessableEntity, "OUT_OF_SERVICE_AREA", err.Error(), nil)
	case errors.Is(err, ErrInvalidTransition), errors.Is(err, ErrValidation):
		response.Error(w, http.StatusUnprocessableEntity, "VALIDATION_ERROR", err.Error(), nil)
	default:
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to process ambulance request", nil)
	}
}
