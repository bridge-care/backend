package consultation

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/platform/response"
)

type Handler struct {
	service Service
	hub     *Hub
}

func NewHandler(service Service, hub *Hub) *Handler {
	return &Handler{
		service: service,
		hub:     hub,
	}
}

func (h *Handler) RegisterRoutes(r chi.Router, authMiddleware func(http.Handler) http.Handler) {
	r.Get("/ws/consultations", h.hub.ServeWS)

	r.Group(func(r chi.Router) {
		r.Use(authMiddleware)
		r.Get("/api/v1/consultations", h.ListConsultations)
		r.Get("/api/v1/consultations/ice-servers", h.GetICEServers)
		r.Post("/api/v1/consultations", h.CreateConsultation)
		r.Get("/api/v1/consultations/{id}", h.GetConsultation)
		r.Get("/api/v1/consultations/{id}/messages", h.ListMessages)
		r.Post("/api/v1/consultations/{id}/summary", h.FileSummary)
		r.Post("/api/v1/consultations/{id}/ws-ticket", h.GenerateWSTicket)
	})
}

func (h *Handler) CreateConsultation(w http.ResponseWriter, r *http.Request) {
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

	var req CreateConsultationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid request body", nil)
		return
	}

	res, err := h.service.CreateConsultation(r.Context(), patientID, &req)
	if err != nil {
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to create consultation", nil)
		return
	}

	response.Success(w, http.StatusCreated, "Consultation initiated successfully", res)
}

func (h *Handler) GetConsultation(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, err := uuid.Parse(idStr)
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid consultation ID", nil)
		return
	}

	c, err := h.service.GetConsultation(r.Context(), id)
	if err != nil {
		response.Error(w, http.StatusNotFound, "NOT_FOUND", "Consultation not found", nil)
		return
	}

	response.Success(w, http.StatusOK, "Consultation details retrieved", c)
}

func (h *Handler) ListMessages(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, err := uuid.Parse(idStr)
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid consultation ID", nil)
		return
	}

	limit := 50
	if lStr := r.URL.Query().Get("limit"); lStr != "" {
		if parsed, err := strconv.Atoi(lStr); err == nil {
			limit = parsed
		}
	}

	messages, err := h.service.ListMessages(r.Context(), id, limit)
	if err != nil {
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to retrieve messages", nil)
		return
	}

	response.Success(w, http.StatusOK, "Messages retrieved successfully", messages)
}

func (h *Handler) FileSummary(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, err := uuid.Parse(idStr)
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid consultation ID", nil)
		return
	}

	var req FileSummaryRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid request body", nil)
		return
	}

	if err := h.service.FileSummary(r.Context(), id, req.MedicalSummary, req.PrescriptionData); err != nil {
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to file summary", nil)
		return
	}

	response.Success(w, http.StatusOK, "Medical summary and prescription filed successfully", map[string]any{
		"consultation_id": id,
		"status":          "SUMMARY_FILED",
	})
}

func (h *Handler) ListConsultations(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetUserClaims(r.Context())
	if !ok {
		response.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "Missing user authentication", nil)
		return
	}

	userID, err := uuid.Parse(claims.UserID)
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_USER_ID", "Invalid user ID format", nil)
		return
	}

	list, err := h.service.ListUserConsultations(r.Context(), userID, claims.Role)
	if err != nil {
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to retrieve consultations", nil)
		return
	}

	response.Success(w, http.StatusOK, "Consultations retrieved successfully", list)
}

func (h *Handler) GetICEServers(w http.ResponseWriter, r *http.Request) {
	servers, err := h.service.GetICEServers(r.Context())
	if err != nil {
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to retrieve ICE servers", nil)
		return
	}

	response.Success(w, http.StatusOK, "ICE servers retrieved successfully", servers)
}

func (h *Handler) GenerateWSTicket(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetUserClaims(r.Context())
	if !ok {
		response.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "Missing user authentication", nil)
		return
	}

	userID, err := uuid.Parse(claims.UserID)
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_USER_ID", "Invalid user ID format", nil)
		return
	}

	idStr := chi.URLParam(r, "id")
	consultationID, err := uuid.Parse(idStr)
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_ID", "Invalid consultation ID", nil)
		return
	}

	c, err := h.service.GetConsultation(r.Context(), consultationID)
	if err != nil {
		response.Error(w, http.StatusNotFound, "NOT_FOUND", "Consultation not found", nil)
		return
	}

	if claims.Role != "ADMIN" && c.PatientID != userID && c.DoctorID != userID {
		response.Error(w, http.StatusForbidden, "FORBIDDEN", "User not authorized for this consultation", nil)
		return
	}

	res, err := h.service.GenerateWSTicketWithRole(r.Context(), userID, claims.Role, consultationID)
	if err != nil {
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to generate websocket ticket", nil)
		return
	}

	response.Success(w, http.StatusOK, "WebSocket ticket generated successfully", res)
}
