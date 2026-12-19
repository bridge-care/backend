package middleware

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

type stubRevocationChecker struct {
	revoked     bool
	userRevoked bool
	err         error
}

func (s *stubRevocationChecker) IsTokenRevoked(_ context.Context, _ string) (bool, error) {
	return s.revoked, s.err
}

func (s *stubRevocationChecker) IsUserTokenRevoked(_ context.Context, _ string, _ time.Time) (bool, error) {
	return s.userRevoked, s.err
}

func signTestJWT(t *testing.T, secret string, claims *UserClaims) string {
	t.Helper()
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	tokenStr, err := token.SignedString([]byte(secret))
	if err != nil {
		t.Fatalf("sign test jwt error: %v", err)
	}
	return tokenStr
}

func TestAuthMiddlewareValidToken(t *testing.T) {
	jwtSecret := "test-secret"
	providerID := "prov-123"
	claims := &UserClaims{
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
	tokenStr := signTestJWT(t, jwtSecret, claims)

	handler := Authenticate(jwtSecret, &stubRevocationChecker{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	handler := Authenticate("secret")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	jwtSecret := "test-secret"
	claims := &UserClaims{
		UserID:    "user-123",
		Role:      "PATIENT",
		TokenType: "refresh",
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        "jti-refresh-1",
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(10 * time.Minute)),
		},
	}
	tokenStr := signTestJWT(t, jwtSecret, claims)

	handler := Authenticate(jwtSecret)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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

func TestAuthMiddlewareRejectsRevokedOrFailedJTI(t *testing.T) {
	jwtSecret := "test-secret"
	claims := &UserClaims{
		UserID:    "user-123",
		Role:      "PATIENT",
		TokenType: "access",
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        "jti-revoked-1",
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(10 * time.Minute)),
		},
	}
	tokenStr := signTestJWT(t, jwtSecret, claims)

	for _, checker := range []*stubRevocationChecker{{revoked: true}, {err: errors.New("redis down")}} {
		handler := Authenticate(jwtSecret, checker)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	jwtSecret := "test-secret"
	claims := &UserClaims{
		UserID:    "doctor-123",
		Email:     "doc@bridgecare.id",
		Role:      "DOCTOR",
		TokenType: "access",
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        "jti-doc-1",
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(10 * time.Minute)),
		},
	}
	tokenStr := signTestJWT(t, jwtSecret, claims)

	authMiddleware := Authenticate(jwtSecret)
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
	jwtSecret := "test-secret"
	tokenStr := signTestJWT(t, jwtSecret, &UserClaims{
		UserID: "p-1", Role: "PATIENT", TokenType: "access",
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        "jti-pat-1",
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Minute)),
		},
	})
	handler := RequestID(Logger(Authenticate(jwtSecret)(RequireRole("ADMIN")(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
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

func TestAuthMiddlewareRejectsMissingTypeJTIAndUserRevoked(t *testing.T) {
	jwtSecret := "test-secret"
	missingType := signTestJWT(t, jwtSecret, &UserClaims{
		UserID:           "u-1",
		Role:             "PATIENT",
		RegisteredClaims: jwt.RegisteredClaims{ID: "jti-1", ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Minute))},
	})
	missingJTI := signTestJWT(t, jwtSecret, &UserClaims{
		UserID:           "u-1",
		Role:             "PATIENT",
		TokenType:        "access",
		RegisteredClaims: jwt.RegisteredClaims{ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Minute))},
	})
	validTok := signTestJWT(t, jwtSecret, &UserClaims{
		UserID:    "u-1",
		Role:      "PATIENT",
		TokenType: "access",
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        "jti-ok",
			IssuedAt:  jwt.NewNumericDate(time.Now().Add(-time.Minute)),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Minute)),
		},
	})
	hs384Tok, _ := jwt.NewWithClaims(jwt.SigningMethodHS384, &UserClaims{
		UserID:           "u-1",
		Role:             "PATIENT",
		TokenType:        "access",
		RegisteredClaims: jwt.RegisteredClaims{ID: "jti-384", ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Minute))},
	}).SignedString([]byte(jwtSecret))

	okHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	for _, tok := range []string{missingType, missingJTI, hs384Tok} {
		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		Authenticate(jwtSecret)(okHandler).ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 rejecting token, got %d", rec.Code)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set("Authorization", "Bearer "+validTok)
	rec := httptest.NewRecorder()
	Authenticate(jwtSecret, &stubRevocationChecker{userRevoked: true})(okHandler).ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when user token revoked timestamp active, got %d", rec.Code)
	}
}
