package booking

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	paymentcontract "github.com/bridge-care/backend/internal/contracts/payment"
	"github.com/bridge-care/backend/internal/platform/authz"
	"github.com/bridge-care/backend/internal/platform/identitycopy"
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
	r.Get("/api/v1/services", h.ListServices)
	r.Get("/api/v1/providers", h.ListProviders)
	r.Get("/api/v1/providers/{id}/slots", h.GetProviderSlots)

	r.Group(func(r chi.Router) {
		r.Use(authMiddleware)
		r.Post("/api/v1/bookings", h.CreateBooking)
		r.Get("/api/v1/bookings", h.ListBookings)
		r.Get("/api/v1/bookings/{id}", h.GetBooking)
		r.Patch("/api/v1/bookings/{id}/status", h.UpdateBookingStatus)
		r.Post("/api/v1/bookings/{id}/summary", h.CreateActionSummary)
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
	q := r.URL.Query()
	page, limit := parsePageLimit(q.Get("page"), q.Get("limit"))
	providers, total, err := h.service.ListProviders(r.Context(), q.Get("role"), q.Get("specialization"), page, limit)
	if err != nil {
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to retrieve providers", nil)
		return
	}
	response.SuccessPaginated(w, http.StatusOK, "Healthcare providers retrieved successfully", providers, page, limit, int64(total))
}

func (h *Handler) GetProviderSlots(w http.ResponseWriter, r *http.Request) {
	providerID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_PROVIDER_ID", "Invalid provider ID format", nil)
		return
	}
	slots, err := h.service.GetProviderSlots(r.Context(), providerID, r.URL.Query().Get("date"))
	if err != nil {
		switch {
		case errors.Is(err, ErrProviderNotFound):
			response.Error(w, http.StatusNotFound, "PROVIDER_NOT_FOUND", err.Error(), nil)
		case errors.Is(err, ErrInvalidDate):
			response.Error(w, http.StatusUnprocessableEntity, "VALIDATION_ERROR", err.Error(), nil)
		default:
			response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to retrieve provider slots", nil)
		}
		return
	}
	response.Success(w, http.StatusOK, "Provider slots retrieved successfully", slots)
}

func (h *Handler) CreateBooking(w http.ResponseWriter, r *http.Request) {
	sub, ok := subjectFromRequest(w, r)
	if !ok {
		return
	}
	if sub.Role != "PATIENT" && sub.Role != "ADMIN" {
		response.Error(w, http.StatusForbidden, "FORBIDDEN", "Only PATIENT or ADMIN can create bookings", nil)
		return
	}
	var req CreateBookingRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid request body", nil)
		return
	}
	res, err := h.service.CreateBooking(r.Context(), sub.UserID, &req)
	if err != nil {
		handleCreateBookingError(w, err)
		return
	}
	response.Success(w, http.StatusCreated, "Booking initiated successfully", res)
}

func (h *Handler) ListBookings(w http.ResponseWriter, r *http.Request) {
	sub, ok := subjectFromRequest(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	page, limit := parsePageLimit(q.Get("page"), q.Get("limit"))
	list, total, err := h.service.ListBookings(r.Context(), sub, q.Get("status"), page, limit)
	if err != nil {
		handleBookingAuthzError(w, err)
		return
	}
	response.SuccessPaginated(w, http.StatusOK, "Bookings retrieved successfully", list, page, limit, int64(total))
}

func (h *Handler) GetBooking(w http.ResponseWriter, r *http.Request) {
	sub, ok := subjectFromRequest(w, r)
	if !ok {
		return
	}
	bookingID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_BOOKING_ID", "Invalid booking ID format", nil)
		return
	}
	b, err := h.service.GetBookingAuthorized(r.Context(), sub, bookingID)
	if err != nil {
		handleBookingAuthzError(w, err)
		return
	}
	response.Success(w, http.StatusOK, "Booking details retrieved successfully", b)
}

func (h *Handler) UpdateBookingStatus(w http.ResponseWriter, r *http.Request) {
	sub, ok := subjectFromRequest(w, r)
	if !ok {
		return
	}
	bookingID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_BOOKING_ID", "Invalid booking ID format", nil)
		return
	}
	var req UpdateBookingStatusRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid request body", nil)
		return
	}
	res, err := h.service.MutateBookingStatus(r.Context(), sub, bookingID, req.Status)
	if err != nil {
		handleBookingAuthzError(w, err)
		return
	}
	response.Success(w, http.StatusOK, "Booking status updated successfully", res)
}

func (h *Handler) CreateActionSummary(w http.ResponseWriter, r *http.Request) {
	sub, ok := subjectFromRequest(w, r)
	if !ok {
		return
	}
	bookingID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_BOOKING_ID", "Invalid booking ID format", nil)
		return
	}
	var req CreateSummaryRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid request body", nil)
		return
	}
	res, err := h.service.CreateActionSummary(r.Context(), sub, bookingID, &req)
	if err != nil {
		handleBookingAuthzError(w, err)
		return
	}
	response.Success(w, http.StatusCreated, "Action summary recorded successfully", res)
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
	var providerID *uuid.UUID
	if claims.ProviderID != nil {
		if parsed, parseErr := uuid.Parse(*claims.ProviderID); parseErr == nil {
			providerID = &parsed
		}
	}
	return authz.Subject{
		UserID:     userID,
		ProviderID: providerID,
		Role:       claims.Role,
		IsVerified: claims.IsVerified,
	}, true
}

func parsePageLimit(rawPage string, rawLimit string) (int, int) {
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

func handleCreateBookingError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, paymentcontract.ErrSnapUnavailable):
		response.Error(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Payment gateway is temporarily unavailable", nil)
	case errors.Is(err, identitycopy.ErrNotReady):
		response.Error(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Patient contact is temporarily unavailable", nil)
	case errors.Is(err, ErrSlotAlreadyLocked), errors.Is(err, ErrTooManyPendingBookings):
		response.Error(w, http.StatusConflict, "SLOT_ALREADY_LOCKED", err.Error(), nil)
	case errors.Is(err, ErrProviderNotFound), errors.Is(err, ErrServiceNotFound):
		response.Error(w, http.StatusNotFound, "NOT_FOUND", err.Error(), nil)
	case errors.Is(err, ErrProviderUnverified):
		response.Error(w, http.StatusForbidden, "PROVIDER_UNVERIFIED", err.Error(), nil)
	case errors.Is(err, ErrInvalidTimeRange), errors.Is(err, ErrValidation):
		response.Error(w, http.StatusUnprocessableEntity, "VALIDATION_ERROR", err.Error(), nil)
	default:
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to create booking", nil)
	}
}

func handleBookingAuthzError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, identitycopy.ErrNotReady):
		response.Error(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Identity data is temporarily unavailable", nil)
	case errors.Is(err, ErrBookingNotFound):
		response.Error(w, http.StatusNotFound, "BOOKING_NOT_FOUND", "Booking record not found", nil)
	case errors.Is(err, ErrSummaryAlreadyExists):
		response.Error(w, http.StatusConflict, "SUMMARY_ALREADY_EXISTS", err.Error(), nil)
	case errors.Is(err, authz.ErrAccessDenied), errors.Is(err, authz.ErrUnverifiedProvider), errors.Is(err, authz.ErrUnassignedProvider):
		response.Error(w, http.StatusForbidden, "FORBIDDEN", err.Error(), nil)
	case errors.Is(err, authz.ErrInvalidStatusMutation), errors.Is(err, ErrInvalidTransition), errors.Is(err, ErrSummaryInvalidState), errors.Is(err, ErrValidation):
		response.Error(w, http.StatusUnprocessableEntity, "INVALID_STATE_OR_INPUT", err.Error(), nil)
	default:
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to process booking request", nil)
	}
}
