package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/middleware"
)

func TestAuthHandlerEndpoints(t *testing.T) {
	repo := &mockAuthRepo{
		usersByEmail: make(map[string]*User),
		usersByID:    make(map[uuid.UUID]*User),
	}
	cfg := &config.Config{
		JWTSecret:              "test-jwt-secret",
		JWTExpiryMinutes:       15,
		RefreshTokenExpiryDays: 7,
	}
	svc := NewService(repo, cfg)
	h := NewHandler(svc)

	r := chi.NewRouter()
	authMiddleware := middleware.Authenticate(cfg.JWTSecret)
	h.RegisterRoutes(r, authMiddleware)

	regBody, _ := json.Marshal(RegisterRequest{
		Email:       "andi@bridgecare.id",
		Password:    "Password123!",
		FullName:    "Andi Wijaya",
		PhoneNumber: "+628123456789",
		Role:        "PATIENT",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/register", bytes.NewReader(regBody))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d", rec.Code)
	}

	loginBody, _ := json.Marshal(LoginRequest{
		Email:    "andi@bridgecare.id",
		Password: "Password123!",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(loginBody))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	cookies := rec.Result().Cookies()
	var refreshCookie *http.Cookie
	for _, c := range cookies {
		if c.Name == "refresh_token" {
			refreshCookie = c
			break
		}
	}
	if refreshCookie == nil {
		t.Fatalf("expected refresh_token cookie")
	}

	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh", nil)
	req.AddCookie(refreshCookie)
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on refresh, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", nil)
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on logout, got %d", rec.Code)
	}
}

func TestAuthHandlerMe(t *testing.T) {
	uID := uuid.New()
	user := &User{
		ID:       uID,
		Email:    "me@bridgecare.id",
		FullName: "Me User",
		Role:     "PATIENT",
		IsActive: true,
	}
	repo := &mockAuthRepo{
		usersByEmail: map[string]*User{"me@bridgecare.id": user},
		usersByID:    map[uuid.UUID]*User{uID: user},
	}
	cfg := &config.Config{JWTSecret: "test-secret"}
	svc := NewService(repo, cfg)
	h := NewHandler(svc)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	claims := &middleware.UserClaims{
		UserID: uID.String(),
		Email:  "me@bridgecare.id",
		Role:   "PATIENT",
	}
	ctx := context.WithValue(req.Context(), middleware.UserContextKey, claims)
	req = req.WithContext(ctx)

	rec := httptest.NewRecorder()
	h.GetMe(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
}
