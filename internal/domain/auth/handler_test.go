package auth_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/domain/auth"
	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/testutil"
)

func buildTestAuthRouter(env *testutil.TestEnv) *chi.Mux {
	cfg := &config.Config{
		AppEnv:                 "test",
		JWTSecret:              "test-access-secret-32-chars-minimum",
		JWTRefreshSecret:       "test-refresh-secret-32-chars-minimum",
		JWTExpiryMinutes:       15,
		RefreshTokenExpiryDays: 7,
	}
	svc := auth.NewService(auth.NewRepository(env.PGPool), cfg, env.RedisClient)
	h := auth.NewHandler(svc, false)

	r := chi.NewRouter()
	h.RegisterRoutes(r, middleware.Authenticate(cfg.JWTSecret, svc))
	return r
}

func doJSONRequest(t *testing.T, r http.Handler, method string, path string, body any, bearer string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode request body error: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestAuthHandlerRejectsLegacyRegisterAndAdminProvider(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	r := buildTestAuthRouter(env)

	legacyRec := doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/register", map[string]string{"email": "x@y.com"}, "")
	if legacyRec.Code != http.StatusNotFound && legacyRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected legacy /auth/register removed, got %d", legacyRec.Code)
	}

	adminRec := doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/register/provider", auth.RegisterProviderRequest{
		Email: "admin.try@bridgecare.id", Password: "Password123!", FullName: "Admin Try", PhoneNumber: "+62811111000",
		Role: "ADMIN", STRNumber: "STR-ADM", SIPNumber: "SIP-ADM", Specialization: "Admin", HourlyRate: decimal.NewFromInt(100000),
	}, "")
	if adminRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for ADMIN provider registration, got %d", adminRec.Code)
	}
}

func TestAuthHandlerPatientLifecycleAndProfileUpdate(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	r := buildTestAuthRouter(env)

	regRec := doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/register/patient", auth.RegisterPatientRequest{
		Email: "andi.handler@bridgecare.id", Password: "Password123!", FullName: "Andi Wijaya", PhoneNumber: "+628123456789",
	}, "")
	if regRec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d body=%s", regRec.Code, regRec.Body.String())
	}

	loginRec := doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/login", auth.LoginRequest{
		Email: "andi.handler@bridgecare.id", Password: "Password123!",
	}, "")
	if loginRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on login, got %d", loginRec.Code)
	}
	var envResp struct {
		Data auth.LoginResponse `json:"data"`
	}
	if err := json.NewDecoder(loginRec.Body).Decode(&envResp); err != nil {
		t.Fatalf("decode login error: %v", err)
	}

	bloodType := "AB+"
	putRec := doJSONRequest(t, r, http.MethodPut, "/api/v1/auth/profile", auth.UpdateProfileRequest{BloodType: &bloodType}, envResp.Data.AccessToken)
	if putRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on profile update, got %d body=%s", putRec.Code, putRec.Body.String())
	}
	meRec := doJSONRequest(t, r, http.MethodGet, "/api/v1/auth/me", nil, envResp.Data.AccessToken)
	if meRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /me, got %d", meRec.Code)
	}

	logoutRec := doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/logout", nil, envResp.Data.AccessToken)
	if logoutRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on logout, got %d", logoutRec.Code)
	}
	if revoked := doJSONRequest(t, r, http.MethodGet, "/api/v1/auth/me", nil, envResp.Data.AccessToken); revoked.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after logout, got %d", revoked.Code)
	}
}

func TestAuthHandlerProviderRegisterAndProfileUpdate(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	r := buildTestAuthRouter(env)

	regRec := doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/register/provider", auth.RegisterProviderRequest{
		Email: "doc.handler@bridgecare.id", Password: "Password123!", FullName: "Dr. Budi Santoso", PhoneNumber: "+628123450099",
		Role: "DOCTOR", STRNumber: "STR-DOC-9911", SIPNumber: "SIP-DOC-9911", Specialization: "Penyakit Dalam", HourlyRate: decimal.NewFromInt(250000),
	}, "")
	if regRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 for provider reg, got %d body=%s", regRec.Code, regRec.Body.String())
	}

	loginRec := doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/login", auth.LoginRequest{
		Email: "doc.handler@bridgecare.id", Password: "Password123!",
	}, "")
	var envResp struct {
		Data auth.LoginResponse `json:"data"`
	}
	if err := json.NewDecoder(loginRec.Body).Decode(&envResp); err != nil {
		t.Fatalf("decode provider login error: %v", err)
	}

	strDoc := "/uploads/str-doc-9911.pdf"
	putRec := doJSONRequest(t, r, http.MethodPut, "/api/v1/auth/profile", auth.UpdateProfileRequest{STRDocumentURL: &strDoc}, envResp.Data.AccessToken)
	if putRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on provider profile update, got %d body=%s", putRec.Code, putRec.Body.String())
	}
}
