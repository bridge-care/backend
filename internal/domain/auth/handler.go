package auth

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/platform/response"
)

type Handler struct {
	service              *Service
	secureCookie         bool
	refreshMaxAgeSeconds int
}

func NewHandler(service *Service, secureCookie bool, refreshExpiryDays int) *Handler {
	if refreshExpiryDays <= 0 {
		refreshExpiryDays = 7
	}
	return &Handler{
		service:              service,
		secureCookie:         secureCookie,
		refreshMaxAgeSeconds: refreshExpiryDays * 86400,
	}
}

func (h *Handler) RegisterRoutes(r chi.Router, authMiddleware func(http.Handler) http.Handler) {
	r.Route("/api/v1/auth", func(r chi.Router) {
		r.Post("/register/patient", h.RegisterPatient)
		r.Post("/register/provider", h.RegisterProvider)
		r.Post("/login", h.Login)
		r.Post("/refresh", h.Refresh)
		r.Post("/logout", h.Logout)

		r.Group(func(r chi.Router) {
			r.Use(authMiddleware)
			r.Get("/me", h.GetMe)
			r.Put("/profile", h.UpdateProfile)
		})
	})
}

func (h *Handler) RegisterPatient(w http.ResponseWriter, r *http.Request) {
	var req RegisterPatientRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid request body", nil)
		return
	}
	res, err := h.service.RegisterPatient(r.Context(), &req)
	if err != nil {
		handleRegisterError(w, err)
		return
	}
	response.Success(w, http.StatusCreated, "Patient registered successfully", res)
}

func (h *Handler) RegisterProvider(w http.ResponseWriter, r *http.Request) {
	var req RegisterProviderRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid request body", nil)
		return
	}
	res, err := h.service.RegisterProvider(r.Context(), &req)
	if err != nil {
		handleRegisterError(w, err)
		return
	}
	response.Success(w, http.StatusCreated, "Healthcare provider registered successfully", res)
}

func (h *Handler) Login(w http.ResponseWriter, r *http.Request) {
	var req LoginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid request body", nil)
		return
	}

	loginResp, refreshToken, err := h.service.Login(r.Context(), &req)
	if err != nil {
		handleLoginError(w, err)
		return
	}
	h.setRefreshCookie(w, refreshToken, h.refreshMaxAgeSeconds)
	response.Success(w, http.StatusOK, "Login successful", loginResp)
}

func (h *Handler) Refresh(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie("refresh_token")
	if err != nil || cookie.Value == "" {
		response.Error(w, http.StatusUnauthorized, "MISSING_REFRESH_TOKEN", "Refresh token cookie is required", nil)
		return
	}

	refreshResp, newRefreshToken, err := h.service.RefreshToken(r.Context(), cookie.Value)
	if err != nil {
		response.Error(w, http.StatusUnauthorized, "INVALID_REFRESH_TOKEN", "Invalid or expired refresh token", nil)
		return
	}
	h.setRefreshCookie(w, newRefreshToken, h.refreshMaxAgeSeconds)
	response.Success(w, http.StatusOK, "Token refreshed successfully", refreshResp)
}

func (h *Handler) Logout(w http.ResponseWriter, r *http.Request) {
	accessToken := extractOptionalBearer(r.Header.Get("Authorization"))
	var refreshToken string
	if cookie, err := r.Cookie("refresh_token"); err == nil {
		refreshToken = cookie.Value
	}

	if err := h.service.Logout(r.Context(), accessToken, refreshToken); err != nil {
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to revoke session", nil)
		return
	}

	h.setRefreshCookie(w, "", -1)
	response.Success(w, http.StatusOK, "Logout successful", nil)
}

func (h *Handler) GetMe(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetUserClaims(r.Context())
	if !ok {
		response.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "User claims not found in context", nil)
		return
	}
	userUUID, err := uuid.Parse(claims.UserID)
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_USER_ID", "Invalid user ID", nil)
		return
	}

	me, err := h.service.GetMe(r.Context(), userUUID)
	if err != nil {
		response.Error(w, http.StatusNotFound, "USER_NOT_FOUND", "User not found", nil)
		return
	}
	response.Success(w, http.StatusOK, "User details retrieved successfully", me)
}

func (h *Handler) UpdateProfile(w http.ResponseWriter, r *http.Request) {
	claims, ok := middleware.GetUserClaims(r.Context())
	if !ok {
		response.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "User claims not found in context", nil)
		return
	}

	var req UpdateProfileRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		response.Error(w, http.StatusBadRequest, "BAD_REQUEST", "Invalid request body", nil)
		return
	}

	me, err := h.service.UpdateProfile(r.Context(), claims, &req)
	if err != nil {
		handleProfileUpdateError(w, err)
		return
	}
	response.Success(w, http.StatusOK, "Profile updated successfully", me)
}

func (h *Handler) setRefreshCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     "refresh_token",
		Value:    value,
		Path:     "/api/v1/auth",
		HttpOnly: true,
		Secure:   h.secureCookie,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   maxAge,
	})
}

func extractOptionalBearer(authHeader string) string {
	parts := strings.SplitN(authHeader, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "bearer") {
		return ""
	}
	return strings.TrimSpace(parts[1])
}

func handleRegisterError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrAdminRegistrationForbidden):
		response.Error(w, http.StatusForbidden, "FORBIDDEN", err.Error(), nil)
	case errors.Is(err, ErrValidation), errors.Is(err, ErrInvalidProviderRole):
		response.Error(w, http.StatusUnprocessableEntity, "VALIDATION_ERROR", err.Error(), nil)
	case errors.Is(err, ErrUserAlreadyExists):
		response.Error(w, http.StatusConflict, "CONFLICT", err.Error(), nil)
	default:
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to register user", nil)
	}
}

func handleLoginError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrInvalidCredentials):
		response.Error(w, http.StatusUnauthorized, "INVALID_CREDENTIALS", "Invalid email or password", nil)
	default:
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to login", nil)
	}
}

func handleProfileUpdateError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrValidation):
		response.Error(w, http.StatusUnprocessableEntity, "VALIDATION_ERROR", err.Error(), nil)
	case errors.Is(err, ErrUserAlreadyExists):
		response.Error(w, http.StatusConflict, "CONFLICT", err.Error(), nil)
	case errors.Is(err, ErrUserNotFound):
		response.Error(w, http.StatusNotFound, "USER_NOT_FOUND", "User not found", nil)
	default:
		response.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Failed to update profile", nil)
	}
}
