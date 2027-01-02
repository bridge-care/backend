package middleware

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/bridge-care/backend/internal/platform/sessionstate"
	"github.com/bridge-care/backend/internal/platform/token/tokentest"
)

type stubRevocationChecker struct {
	revoked bool
	err     error
}

func (s *stubRevocationChecker) IsSessionRevoked(_ context.Context, _ sessionstate.Session) (bool, error) {
	return s.revoked, s.err
}

func TestAuthMiddlewareValidToken(t *testing.T) {
	signer, verifier := tokentest.New(t)
	providerID := "prov-123"
	claims := UserClaims{
		UserID:     "user-123",
		ProviderID: &providerID,
		Email:      "test@bridgecare.id",
		Role:       "NURSE",
		IsVerified: true,
		TokenType:  "access",
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        "jti-valid-1",
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(10 * time.Minute)),
		},
	}
	tokenStr := tokentest.Sign(t, signer, claims)

	handler := Authenticate(verifier, &stubRevocationChecker{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		userClaims, ok := GetUserClaims(r.Context())
		if !ok || userClaims.UserID != "user-123" || userClaims.ProviderID == nil || *userClaims.ProviderID != providerID || !userClaims.IsVerified {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set("Authorization", "Bearer "+tokenStr)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected code %d, got %d", http.StatusOK, rec.Code)
	}
}

func TestAuthMiddlewareMissingHeader(t *testing.T) {
	_, verifier := tokentest.New(t)
	handler := Authenticate(verifier)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected code %d, got %d", http.StatusUnauthorized, rec.Code)
	}
}

func TestAuthMiddlewareRejectsRefreshTokenType(t *testing.T) {
	signer, verifier := tokentest.New(t)
	claims := UserClaims{
		UserID:    "user-123",
		Role:      "PATIENT",
		TokenType: "refresh",
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        "jti-refresh-1",
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(10 * time.Minute)),
		},
	}
	tokenStr := tokentest.Sign(t, signer, claims)

	handler := Authenticate(verifier)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set("Authorization", "Bearer "+tokenStr)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected code %d when using refresh token as access token, got %d", http.StatusUnauthorized, rec.Code)
	}
}

func TestAuthMiddlewareRejectsRevokedSessionOrCheckerError(t *testing.T) {
	signer, verifier := tokentest.New(t)
	claims := UserClaims{
		UserID:    "user-123",
		Role:      "PATIENT",
		TokenType: "access",
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        "jti-revoked-1",
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(10 * time.Minute)),
		},
	}
	tokenStr := tokentest.Sign(t, signer, claims)

	for _, checker := range []*stubRevocationChecker{{revoked: true}, {err: errors.New("redis down")}} {
		handler := Authenticate(verifier, checker)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		req.Header.Set("Authorization", "Bearer "+tokenStr)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected code %d for revoked/error check, got %d", http.StatusUnauthorized, rec.Code)
		}
	}
}

func TestRequireRole(t *testing.T) {
	signer, verifier := tokentest.New(t)
	claims := UserClaims{
		UserID:    "doctor-123",
		Email:     "doc@bridgecare.id",
		Role:      "DOCTOR",
		TokenType: "access",
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        "jti-doc-1",
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(10 * time.Minute)),
		},
	}
	tokenStr := tokentest.Sign(t, signer, claims)

	authMiddleware := Authenticate(verifier)
	roleMiddleware := RequireRole("DOCTOR", "ADMIN")
	handler := authMiddleware(roleMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set("Authorization", "Bearer "+tokenStr)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected code %d, got %d", http.StatusOK, rec.Code)
	}
}

func TestRequireRoleForbiddenAndRequestMiddlewares(t *testing.T) {
	signer, verifier := tokentest.New(t)
	tokenStr := tokentest.Sign(t, signer, UserClaims{
		UserID: "p-1", Role: "PATIENT", TokenType: "access",
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        "jti-pat-1",
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Minute)),
		},
	})
	handler := RequestID(Logger(Authenticate(verifier)(RequireRole("ADMIN")(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))))

	req := httptest.NewRequest(http.MethodGet, "/admin-only", nil)
	req.Header.Set("Authorization", "Bearer "+tokenStr)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || rec.Header().Get("X-Request-ID") == "" {
		t.Fatalf("expected 403 and generated X-Request-ID, got code=%d reqID=%q", rec.Code, rec.Header().Get("X-Request-ID"))
	}
}

func TestAuthMiddlewareRejectsMissingTypeOrJTI(t *testing.T) {
	signer, verifier := tokentest.New(t)
	missingType := tokentest.Sign(t, signer, UserClaims{
		UserID:           "u-1",
		Role:             "PATIENT",
		RegisteredClaims: jwt.RegisteredClaims{ID: "jti-1", ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Minute))},
	})
	missingJTI := tokentest.Sign(t, signer, UserClaims{
		UserID:           "u-1",
		Role:             "PATIENT",
		TokenType:        "access",
		RegisteredClaims: jwt.RegisteredClaims{ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Minute))},
	})
	okHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	for _, tok := range []string{missingType, missingJTI} {
		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		Authenticate(verifier)(okHandler).ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 rejecting token, got %d", rec.Code)
		}
	}

}
