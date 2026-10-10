package booking

import (
	"encoding/json"
	"net/http"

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
	r.Get("/api/v1/services", h.ListServices)
	r.Get("/api/v1/providers", h.ListProviders)

	r.Group(func(r chi.Router) {
		r.Use(authMiddleware)
		r.Post("/api/v1/bookings", h.CreateBooking)
		r.Get("/api/v1/bookings", h.ListMyBookings)
		r.Get("/api/v1/bookings/{id}", h.GetBooking)
	})
}

func (h *Handler) ListServices(w http.ResponseWriter, r *http.Request) {
	services, err := h.service.ListServices(r.Context())
	if err != nil {
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to retrieve services", nil)
		return
	}
	response.Success(w, http.StatusOK, "Services retrieved successfully", services)
}

func (h *Handler) ListProviders(w http.ResponseWriter, r *http.Request) {
	specialization := r.URL.Query().Get("specialization")
	providers, err := h.service.ListProviders(r.Context(), specialization)
	if err != nil {
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to retrieve providers", nil)
		return
	}
	response.Success(w, http.StatusOK, "Healthcare providers retrieved successfully", providers)
}

func (h *Handler) CreateBooking(w http.ResponseWriter, r *http.Request) {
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

	var req CreateBookingRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid request body", nil)
		return
	}

	res, err := h.service.CreateBooking(r.Context(), patientID, &req)
	if err != nil {
		if err == ErrSlotAlreadyLocked {
			response.Error(w, http.StatusConflict, "SLOT_ALREADY_LOCKED", err.Error(), nil)
			return
		}
		if err == ErrProviderNotFound {
			response.Error(w, http.StatusNotFound, "PROVIDER_NOT_FOUND", err.Error(), nil)
			return
		}
		if err == ErrInvalidTimeRange {
			response.Error(w, http.StatusUnprocessableEntity, "INVALID_TIME_RANGE", err.Error(), nil)
			return
		}
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to create booking", nil)
		return
	}

	response.Success(w, http.StatusCreated, "Booking initiated successfully", res)
}

func (h *Handler) GetBooking(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	bookingID, err := uuid.Parse(idStr)
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_BOOKING_ID", "Invalid booking ID format", nil)
		return
	}

	b, err := h.service.GetBooking(r.Context(), bookingID)
	if err != nil {
		response.Error(w, http.StatusNotFound, "BOOKING_NOT_FOUND", "Booking record not found", nil)
		return
	}

	response.Success(w, http.StatusOK, "Booking details retrieved successfully", b)
}

func (h *Handler) ListMyBookings(w http.ResponseWriter, r *http.Request) {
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

	list, err := h.service.ListMyBookings(r.Context(), patientID)
	if err != nil {
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to retrieve bookings", nil)
		return
	}

	response.Success(w, http.StatusOK, "Bookings retrieved successfully", list)
}
