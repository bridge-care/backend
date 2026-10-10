package payment

import (
	"encoding/json"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/bridge-care/backend/internal/platform/response"
)

type Handler struct {
	service Service
}

func NewHandler(service Service) *Handler {
	return &Handler{service: service}
}

func (h *Handler) RegisterRoutes(r chi.Router, authMiddleware func(http.Handler) http.Handler) {
	r.Post("/api/v1/payments/midtrans-webhook", h.HandleMidtransWebhook)

	r.Group(func(r chi.Router) {
		r.Use(authMiddleware)
		r.Post("/api/v1/payments/snap-token", h.CreateSnapToken)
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
		if err == ErrInvalidSignature {
			response.Error(w, http.StatusUnauthorized, "INVALID_SIGNATURE", "Webhook signature verification failed", nil)
			return
		}
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to process webhook event", nil)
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
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to generate Snap token", nil)
		return
	}

	response.Success(w, http.StatusOK, "Snap token generated", res)
}

func (h *Handler) GetPayment(w http.ResponseWriter, r *http.Request) {
	orderID := chi.URLParam(r, "order_id")
	p, err := h.service.GetPayment(r.Context(), orderID)
	if err != nil {
		response.Error(w, http.StatusNotFound, "NOT_FOUND", "Payment not found", nil)
		return
	}

	response.Success(w, http.StatusOK, "Payment details retrieved", p)
}
