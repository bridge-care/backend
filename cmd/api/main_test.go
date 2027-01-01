package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"syscall"
	"testing"

	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/servicehost"
	"github.com/bridge-care/backend/internal/platform/token"
	"github.com/bridge-care/backend/internal/platform/token/tokentest"
	"github.com/bridge-care/backend/services/identity"
)

func TestServeWithGracefulShutdownReturnsBindError(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	host, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if err := servicehost.Serve(t.Context(), host, port, http.NotFoundHandler()); !errors.Is(err, syscall.EADDRINUSE) {
		t.Fatalf("expected address in use, got %v", err)
	}
}

func TestServeWithGracefulShutdownReturnsNilOnStop(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := servicehost.Serve(ctx, "127.0.0.1", "0", http.NotFoundHandler()); err != nil {
		t.Fatalf("expected normal shutdown, got %v", err)
	}
}

func TestJWKSRouteIsPublic(t *testing.T) {
	signer := tokentest.NewSigner(t)
	r := buildRouter(&config.Config{}, nil, nil, &domainHandlers{identity: identity.New(nil, nil, &config.Config{}, signer).Routes})
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, token.JWKSPath, nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "public, max-age=300" {
		t.Fatalf("unexpected public JWKS response: %d %v", rec.Code, rec.Header())
	}
}

func TestHealthHandlerHealthy(t *testing.T) {
	h := newHealthHandler(
		func(context.Context) error { return nil },
		func(context.Context) error { return nil },
	)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	rec := httptest.NewRecorder()
	rec.Header().Set("X-Request-ID", "req-health-ok")
	h(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	var body struct {
		Success bool              `json:"success"`
		Data    map[string]string `json:"data"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if !body.Success || body.Data["postgres"] != "up" || body.Data["redis"] != "up" {
		t.Fatalf("unexpected health response: %+v", body)
	}
	if body.Data["version"] != "0.1.0" {
		t.Fatalf("expected release version 0.1.0, got %q", body.Data["version"])
	}
}

func TestHealthHandlerUnavailableReturns503(t *testing.T) {
	h := newHealthHandler(
		func(context.Context) error { return errors.New("db down") },
		func(context.Context) error { return nil },
	)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	rec := httptest.NewRecorder()
	h(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d", rec.Code)
	}

	var body struct {
		Success bool `json:"success"`
		Error   struct {
			Code    string            `json:"code"`
			Details map[string]string `json:"details"`
		} `json:"error"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if body.Success || body.Error.Code != "SERVICE_UNAVAILABLE" {
		t.Fatalf("unexpected error payload: %+v", body)
	}
	if body.Error.Details["postgres"] != "down" || body.Error.Details["redis"] != "up" {
		t.Fatalf("unexpected status details: %+v", body.Error.Details)
	}
}

func TestSwaggerGuardDisabledReturns404(t *testing.T) {
	cfg := &config.Config{
		AppEnv:         "production",
		SwaggerEnabled: false,
		AllowedOrigins: []string{"http://localhost:5173"},
	}
	r := buildRouter(cfg, nil, nil, nil)

	for _, path := range []string{"/swagger", "/swagger/", "/swagger/index.html", "/swagger/openapi.yaml"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for %s when swagger disabled, got %d", path, rec.Code)
		}
	}
}

func TestSwaggerGuardEnabledServesOpenAPI(t *testing.T) {
	cfg := &config.Config{
		AppEnv:         "development",
		SwaggerEnabled: true,
		AllowedOrigins: []string{"http://localhost:5173"},
	}
	r := buildRouter(cfg, nil, nil, nil)

	req := httptest.NewRequest(http.MethodGet, "/swagger/openapi.yaml", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for /swagger/openapi.yaml when enabled, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "openapi: 3.1.0") {
		t.Fatalf("expected OpenAPI 3.1.0 content, got: %.120s", rec.Body.String())
	}

	reqUI := httptest.NewRequest(http.MethodGet, "/swagger/index.html", nil)
	recUI := httptest.NewRecorder()
	r.ServeHTTP(recUI, reqUI)
	if recUI.Code != http.StatusOK {
		t.Fatalf("expected 200 for /swagger/index.html, got %d", recUI.Code)
	}
}

func TestCORSPreflightAllowsIdempotencyTraceparentAndExposesRetryAfter(t *testing.T) {
	cfg := &config.Config{
		AllowedOrigins: []string{"http://localhost:5173"},
	}
	r := buildRouter(cfg, nil, nil, nil)

	req := httptest.NewRequest(http.MethodOptions, "/api/v1/health", nil)
	req.Header.Set("Origin", "http://localhost:5173")
	req.Header.Set("Access-Control-Request-Method", "POST")
	req.Header.Set("Access-Control-Request-Headers", "Authorization, Idempotency-Key, traceparent")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK && rec.Code != http.StatusNoContent {
		t.Fatalf("expected 200/204 preflight, got %d", rec.Code)
	}
	allowedHeaders := strings.ToLower(rec.Header().Get("Access-Control-Allow-Headers"))
	if !strings.Contains(allowedHeaders, "idempotency-key") || !strings.Contains(allowedHeaders, "traceparent") {
		t.Fatalf("expected Idempotency-Key and traceparent in Access-Control-Allow-Headers, got %q", allowedHeaders)
	}

	reqGet := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	reqGet.Header.Set("Origin", "http://localhost:5173")
	recGet := httptest.NewRecorder()
	r.ServeHTTP(recGet, reqGet)
	exposed := strings.ToLower(recGet.Header().Get("Access-Control-Expose-Headers"))
	if !strings.Contains(exposed, "retry-after") {
		t.Fatalf("expected Retry-After in Access-Control-Expose-Headers, got %q", exposed)
	}
}

func TestOpenAPISpecValid31(t *testing.T) {
	raw, err := os.ReadFile("../../docs/openapi/openapi.yaml")
	if err != nil {
		raw, err = os.ReadFile("docs/openapi/openapi.yaml")
	}
	if err != nil {
		t.Fatalf("read openapi spec error: %v", err)
	}
	content := string(raw)
	if !strings.Contains(content, "openapi: 3.1.0") {
		t.Fatalf("expected openapi: 3.1.0 header")
	}

	requiredPaths := []string{
		"/api/v1/health:",
		"/api/v1/auth/login:",
		"/api/v1/bookings:",
		"/api/v1/payments/midtrans-webhook:",
		"/api/v1/doctors/{id}/schedules:",
		"/api/v1/doctors/me/schedules:",
		"/api/v1/consultations:",
		"/api/v1/consultations/{id}/end:",
		"/api/v1/consultations/{id}/summary:",
		"/api/v1/consultations/{id}/ice-servers:",
		"/api/v1/uploads/{id}:",
		"/ws/consultations:",
		"/api/v1/ambulance/requests:",
		"/api/v1/ambulance/fleets:",
		"/api/v1/ambulance/ws-ticket:",
		"/ws/ambulance:",
		"/api/v1/admin/providers:",
		"/api/v1/admin/services:",
		"/api/v1/admin/fleets:",
		"/api/v1/admin/ledger-entries:",
		"/api/v1/admin/refunds:",
		"/api/v1/admin/metrics:",
		"/api/v1/admin/audit-logs:",
	}
	for _, p := range requiredPaths {
		if !strings.Contains(content, p) {
			t.Fatalf("expected path %s in openapi.yaml", p)
		}
	}
	if strings.Contains(content, "/api/v1/payments/snap-token:") {
		t.Fatalf("expected removed path /api/v1/payments/snap-token: absent from openapi.yaml")
	}

	reRef := regexp.MustCompile(`\$ref:\s*'#/components/([a-zA-Z]+)/([^']+)'`)
	matches := reRef.FindAllStringSubmatch(content, -1)
	if len(matches) == 0 {
		t.Fatalf("expected $ref references in openapi.yaml")
	}
	for _, m := range matches {
		name := m[2]
		if !strings.Contains(content, "\n    "+name+":") {
			t.Fatalf("unresolved component $ref #/components/%s/%s", m[1], name)
		}
	}
}

func TestStartupConnectionCauseDoesNotExposeDSN(t *testing.T) {
	cfg := &config.Config{DatabaseURL: "postgres://secret-user:secret-password@%zz.invalid/bridgecare"}
	err := servicehost.Run("api", os.DirFS("migrations"), cfg, nil)
	if err == nil || !strings.Contains(err.Error(), "invalid PostgreSQL connection settings") {
		t.Fatalf("missing sanitized cause: %v", err)
	}
	if strings.Contains(err.Error(), "secret-") || strings.Contains(err.Error(), "postgres://") {
		t.Fatal("startup error exposes connection settings")
	}
}
