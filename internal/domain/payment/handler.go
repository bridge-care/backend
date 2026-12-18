package payment

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/authz"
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
	r.Post("/api/v1/payments/midtrans-webhook", h.HandleMidtransWebhook)
	r.Post("/api/v1/payments/webhooks/midtrans", h.HandleMidtransWebhook)

	r.Group(func(r chi.Router) {
		r.Use(authMiddleware)
		r.Post("/api/v1/payments/snap-token", h.CreateSnapToken)
		r.Get("/api/v1/payments", h.ListPayments)
		r.Get("/api/v1/payments/{order_id}", h.GetPayment)
	})
}

func (h *Handler) HandleMidtransWebhook(w http.ResponseWriter, r *http.Request) {
	var payload MidtransWebhookPayload
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid webhook JSON payload", nil)
		return
	}

	res, err := h.service.ProcessWebhook(r.Context(), &payload)
	if err != nil {
		handleWebhookError(w, err)
		return
	}
	response.Success(w, http.StatusOK, "Webhook event processed", res)
}

func (h *Handler) CreateSnapToken(w http.ResponseWriter, r *http.Request) {
	var req CreateSnapTokenRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid request body", nil)
		return
	}
	res, err := h.service.CreateSnapTransaction(r.Context(), &req)
	if err != nil {
		if errors.Is(err, ErrValidation) {
			response.Error(w, http.StatusUnprocessableEntity, "VALIDATION_ERROR", err.Error(), nil)
			return
		}
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to generate Snap token", nil)
		return
	}
	response.Success(w, http.StatusOK, "Snap token generated", res)
}

func (h *Handler) ListPayments(w http.ResponseWriter, r *http.Request) {
	sub, ok := subjectFromClaims(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	page, limit := parsePageLimit(q.Get("page"), q.Get("limit"))
	list, total, err := h.service.ListPayments(r.Context(), sub, q.Get("status"), q.Get("service_type"), page, limit)
	if err != nil {
		if errors.Is(err, authz.ErrAccessDenied) {
			response.Error(w, http.StatusForbidden, "FORBIDDEN", err.Error(), nil)
			return
		}
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to list payments", nil)
		return
	}
	response.SuccessPaginated(w, http.StatusOK, "Payments retrieved successfully", list, page, limit, int64(total))
}

func (h *Handler) GetPayment(w http.ResponseWriter, r *http.Request) {
	sub, ok := subjectFromClaims(w, r)
	if !ok {
		return
	}
	orderID := chi.URLParam(r, "order_id")
	p, err := h.service.GetPaymentAuthorized(r.Context(), sub, orderID)
	if err != nil {
		switch {
		case errors.Is(err, ErrPaymentNotFound):
			response.Error(w, http.StatusNotFound, "NOT_FOUND", "Payment not found", nil)
		case errors.Is(err, authz.ErrAccessDenied):
			response.Error(w, http.StatusForbidden, "FORBIDDEN", err.Error(), nil)
		default:
			response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to retrieve payment", nil)
		}
		return
	}
	response.Success(w, http.StatusOK, "Payment details retrieved", p)
}

func subjectFromClaims(w http.ResponseWriter, r *http.Request) (authz.Subject, bool) {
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
	return authz.Subject{UserID: userID, Role: claims.Role, IsVerified: claims.IsVerified}, true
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

func handleWebhookError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrInvalidSignature):
		response.Error(w, http.StatusUnauthorized, "INVALID_SIGNATURE", "Webhook signature verification failed", nil)
	case errors.Is(err, ErrPaymentNotFound):
		response.Error(w, http.StatusNotFound, "PAYMENT_NOT_FOUND", err.Error(), nil)
	case errors.Is(err, ErrGrossAmountMismatch), errors.Is(err, ErrValidation):
		response.Error(w, http.StatusUnprocessableEntity, "VALIDATION_ERROR", err.Error(), nil)
	case errors.Is(err, ErrWebhookLockAcquire):
		response.Error(w, http.StatusConflict, "WEBHOOK_LOCKED", err.Error(), nil)
	default:
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to process webhook event", nil)
	}
}
