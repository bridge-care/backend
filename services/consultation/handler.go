package consultation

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
	r.Get("/ws/consultations", h.hub.ServeWS)
	r.Get("/api/v1/doctors/{id}/schedules", h.GetDoctorSchedules)

	r.Group(func(r chi.Router) {
		r.Use(authMiddleware)
		r.Put("/api/v1/doctors/me/schedules", h.UpdateMySchedules)
		r.Get("/api/v1/consultations", h.ListConsultations)
		r.Post("/api/v1/consultations", h.CreateConsultation)
		r.Get("/api/v1/consultations/{id}", h.GetConsultation)
		r.Get("/api/v1/consultations/{id}/ice-servers", h.GetICEServers)
		r.Get("/api/v1/consultations/{id}/messages", h.ListMessages)
		r.Post("/api/v1/consultations/{id}/end", h.EndConsultation)
		r.Post("/api/v1/consultations/{id}/summary", h.FileSummary)
		r.Post("/api/v1/consultations/{id}/ws-ticket", h.GenerateWSTicket)
	})
}

func (h *Handler) GetDoctorSchedules(w http.ResponseWriter, r *http.Request) {
	doctorID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_DOCTOR_ID", "Invalid doctor ID format", nil)
		return
	}
	schedules, err := h.service.GetDoctorSchedules(r.Context(), doctorID, r.URL.Query().Get("date"))
	if err != nil {
		handleConsultationError(w, err)
		return
	}
	response.Success(w, http.StatusOK, "Doctor schedules retrieved successfully", schedules)
}

func (h *Handler) UpdateMySchedules(w http.ResponseWriter, r *http.Request) {
	sub, ok := subjectFromRequest(w, r)
	if !ok {
		return
	}
	var req UpsertDoctorSchedulesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid request body", nil)
		return
	}
	schedules, err := h.service.UpdateMySchedules(r.Context(), sub, &req)
	if err != nil {
		handleConsultationError(w, err)
		return
	}
	response.Success(w, http.StatusOK, "Doctor schedules updated successfully", schedules)
}

func (h *Handler) CreateConsultation(w http.ResponseWriter, r *http.Request) {
	sub, ok := subjectFromRequest(w, r)
	if !ok {
		return
	}
	if sub.Role != "PATIENT" && sub.Role != "ADMIN" {
		response.Error(w, http.StatusForbidden, "FORBIDDEN", "Only PATIENT or ADMIN can create consultations", nil)
		return
	}
	var req CreateConsultationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid request body", nil)
		return
	}
	res, err := h.service.CreateConsultation(r.Context(), sub.UserID, &req)
	if err != nil {
		handleConsultationError(w, err)
		return
	}
	response.Success(w, http.StatusCreated, "Consultation initiated successfully", res)
}

func (h *Handler) GetConsultation(w http.ResponseWriter, r *http.Request) {
	sub, ok := subjectFromRequest(w, r)
	if !ok {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid consultation ID", nil)
		return
	}
	c, err := h.service.GetConsultationAuthorized(r.Context(), sub, id)
	if err != nil {
		handleConsultationError(w, err)
		return
	}
	response.Success(w, http.StatusOK, "Consultation details retrieved", c)
}

func (h *Handler) ListMessages(w http.ResponseWriter, r *http.Request) {
	sub, ok := subjectFromRequest(w, r)
	if !ok {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid consultation ID", nil)
		return
	}
	limit := 50
	if lStr := r.URL.Query().Get("limit"); lStr != "" {
		if parsed, parseErr := strconv.Atoi(lStr); parseErr == nil {
			limit = parsed
		}
	}
	messages, err := h.service.ListMessagesAuthorized(r.Context(), sub, id, limit)
	if err != nil {
		handleConsultationError(w, err)
		return
	}
	response.Success(w, http.StatusOK, "Messages retrieved successfully", messages)
}

func (h *Handler) EndConsultation(w http.ResponseWriter, r *http.Request) {
	sub, ok := subjectFromRequest(w, r)
	if !ok {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid consultation ID", nil)
		return
	}
	res, err := h.service.EndConsultation(r.Context(), sub, id)
	if err != nil {
		handleConsultationError(w, err)
		return
	}
	response.Success(w, http.StatusOK, "Consultation ended successfully", res)
}

func (h *Handler) FileSummary(w http.ResponseWriter, r *http.Request) {
	sub, ok := subjectFromRequest(w, r)
	if !ok {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid consultation ID", nil)
		return
	}
	var req FileSummaryRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid request body", nil)
		return
	}
	if err := h.service.FileSummary(r.Context(), sub, id, &req); err != nil {
		handleConsultationError(w, err)
		return
	}
	response.Success(w, http.StatusOK, "Medical summary and prescription filed successfully", map[string]any{
		"consultation_id": id,
		"status":          "SUMMARY_FILED",
	})
}

func (h *Handler) ListConsultations(w http.ResponseWriter, r *http.Request) {
	sub, ok := subjectFromRequest(w, r)
	if !ok {
		return
	}
	list, err := h.service.ListUserConsultations(r.Context(), sub)
	if err != nil {
		handleConsultationError(w, err)
		return
	}
	response.Success(w, http.StatusOK, "Consultations retrieved successfully", list)
}

func (h *Handler) GetICEServers(w http.ResponseWriter, r *http.Request) {
	sub, ok := subjectFromRequest(w, r)
	if !ok {
		return
	}
	consultationID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid consultation ID", nil)
		return
	}
	servers, err := h.service.GetICEServers(r.Context(), sub, consultationID)
	if err != nil {
		handleConsultationError(w, err)
		return
	}
	response.Success(w, http.StatusOK, "ICE servers retrieved successfully", servers)
}

func (h *Handler) GenerateWSTicket(w http.ResponseWriter, r *http.Request) {
	sub, ok := subjectFromRequest(w, r)
	if !ok {
		return
	}
	consultationID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid consultation ID", nil)
		return
	}
	claims, _ := middleware.GetUserClaims(r.Context())
	res, err := h.service.GenerateWSTicket(r.Context(), sub, consultationID, sessionstate.FromClaims(claims))
	if err != nil {
		handleConsultationError(w, err)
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

func handleConsultationError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, paymentcontract.ErrSnapUnavailable):
		response.Error(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Payment gateway is temporarily unavailable", nil)
	case errors.Is(err, identitycopy.ErrNotReady):
		response.Error(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Patient contact is temporarily unavailable", nil)
	case errors.Is(err, ErrConsultationNotFound), errors.Is(err, ErrDoctorNotFound):
		response.Error(w, http.StatusNotFound, "NOT_FOUND", err.Error(), nil)
	case errors.Is(err, authz.ErrAccessDenied), errors.Is(err, authz.ErrUnverifiedProvider), errors.Is(err, authz.ErrUnassignedProvider), errors.Is(err, ErrProviderUnverified):
		response.Error(w, http.StatusForbidden, "FORBIDDEN", err.Error(), nil)
	case errors.Is(err, ErrInvalidSessionState), errors.Is(err, ErrDoctorUnavailable), errors.Is(err, ErrQuotaExceeded):
		response.Error(w, http.StatusConflict, "RESOURCE_CONFLICT", err.Error(), nil)
	case errors.Is(err, ErrValidation):
		response.Error(w, http.StatusUnprocessableEntity, "VALIDATION_ERROR", err.Error(), nil)
	default:
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to process consultation request", nil)
	}
}
