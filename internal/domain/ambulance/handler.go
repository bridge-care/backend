package ambulance

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/platform/response"
)

type Handler struct {
	service Service
}

func NewHandler(service Service) *Handler {
	return &Handler{service: service}
}

func (h *Handler) RegisterRoutes(r chi.Router, authMiddleware func(http.Handler) http.Handler) {
	r.Group(func(r chi.Router) {
		r.Use(authMiddleware)
		r.Post("/api/v1/ambulance/requests", h.CreateRequest)
		r.Get("/api/v1/ambulance/requests/{id}", h.GetRequest)
		r.Post("/api/v1/ambulance/driver/location", h.SubmitDriverLocation)
		r.Patch("/api/v1/ambulance/requests/{id}/status", h.UpdateStatus)
	})
}

func (h *Handler) CreateRequest(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetUserClaims(r.Context())
	if !ok {
		response.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "Missing user authentication", nil)
		return
	}

	patientID, err := uuid.Parse(claims.UserID)
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_USER_ID", "Invalid patient id format", nil)
		return
	}

	var req CreateAmbulanceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid request body", nil)
		return
	}

	res, err := h.service.CreateRequest(r.Context(), patientID, &req)
	if err != nil {
		if err == ErrOutOfServiceArea {
			response.Error(w, http.StatusUnprocessableEntity, "OUT_OF_SERVICE_AREA", err.Error(), nil)
			return
		}
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to dispatch ambulance", nil)
		return
	}

	response.Success(w, http.StatusCreated, "Ambulance request dispatched", res)
}

func (h *Handler) GetRequest(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, err := uuid.Parse(idStr)
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid request ID", nil)
		return
	}

	req, fleetDetails, err := h.service.GetRequest(r.Context(), id)
	if err != nil {
		response.Error(w, http.StatusNotFound, "NOT_FOUND", "Ambulance request not found", nil)
		return
	}

	response.Success(w, http.StatusOK, "Ambulance request details retrieved", map[string]any{
		"request_id":           req.ID,
		"request_code":         req.RequestCode,
		"status":               req.Status,
		"pickup_address":       req.PickupAddress,
		"destination_hospital": req.DestinationHospitalName,
		"fleet":                fleetDetails,
	})
}

func (h *Handler) SubmitDriverLocation(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetUserClaims(r.Context())
	if !ok {
		response.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "Missing user authentication", nil)
		return
	}

	driverID, err := uuid.Parse(claims.UserID)
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_USER_ID", "Invalid driver id", nil)
		return
	}

	var req DriverLocationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid request body", nil)
		return
	}

	if err := h.service.SubmitDriverLocation(r.Context(), driverID, req.Latitude, req.Longitude); err != nil {
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to record telemetry location", nil)
		return
	}

	response.Success(w, http.StatusOK, "Location telemetry recorded", map[string]any{
		"recorded":    true,
		"recorded_at": time.Now(),
	})
}

func (h *Handler) UpdateStatus(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, err := uuid.Parse(idStr)
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid request ID", nil)
		return
	}

	var req UpdateStatusRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid request body", nil)
		return
	}

	if err := h.service.UpdateStatus(r.Context(), id, req.Status); err != nil {
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to update status", nil)
		return
	}

	response.Success(w, http.StatusOK, "Status updated successfully", map[string]any{
		"request_id": id,
		"status":     req.Status,
	})
}
