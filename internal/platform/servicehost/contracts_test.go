package servicehost

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/middleware"
)

func TestStartupPostgresErrorDoesNotExposeDSN(t *testing.T) {
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}

	const user, password = "dsn-fixture-user", "dsn-fixture-password"
	dsn := url.URL{
		Scheme: "postgres", User: url.UserPassword(user, password), Host: addr,
		Path: "/bridgecare", RawQuery: "sslmode=disable&connect_timeout=1",
	}
	for _, tc := range []struct{ name, dsn, cause string }{
		{"malformed", strings.Replace(dsn.String(), addr, "%zz.invalid", 1), "invalid PostgreSQL connection settings"},
		{"unreachable", dsn.String(), "connection refused"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{DatabaseURL: tc.dsn, NATSURL: "nats://127.0.0.1:28484"}
			err := Run("identity", nil, cfg, nil)
			if err == nil {
				t.Fatal("expected PostgreSQL startup failure")
			}
			for _, forbidden := range []string{user, password, tc.dsn, "postgres://", "postgresql://"} {
				if strings.Contains(err.Error(), forbidden) {
					t.Fatal("startup error exposes PostgreSQL connection settings")
				}
			}
			if !strings.Contains(err.Error(), tc.cause) {
				t.Errorf("got %v, want sanitized cause %q", err, tc.cause)
			}
		})
	}
}

func TestRouterCORS(t *testing.T) {
	const origin = "http://127.0.0.1:28487"
	router := Router(Module{}, false, nil, middleware.CORS([]string{origin}))
	for _, tc := range []struct{ name, origin, wantOrigin string }{
		{"allowed", origin, origin},
		{"foreign", "https://foreign.example", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			preflight := httptest.NewRequest(http.MethodOptions, HealthPath, nil)
			preflight.Header.Set("Origin", tc.origin)
			preflight.Header.Set("Access-Control-Request-Method", http.MethodPost)
			preflight.Header.Set("Access-Control-Request-Headers", "Authorization, Idempotency-Key, traceparent")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, preflight)
			if tc.wantOrigin != "" && rec.Code != http.StatusOK && rec.Code != http.StatusNoContent {
				t.Errorf("preflight status = %d, want 200 or 204", rec.Code)
			}
			if got := rec.Header().Get("Access-Control-Allow-Origin"); got != tc.wantOrigin {
				t.Errorf("preflight allowed origin = %q, want %q", got, tc.wantOrigin)
			}
			allowed := rec.Header().Get("Access-Control-Allow-Headers")
			if tc.wantOrigin == "" && allowed != "" {
				t.Errorf("foreign origin got allowed headers %q", allowed)
			}
			if tc.wantOrigin != "" {
				for _, name := range []string{"Authorization", "Idempotency-Key", "traceparent"} {
					if !containsHeaderName(allowed, name) {
						t.Errorf("preflight allowed headers = %q, missing %s", allowed, name)
					}
				}
			}

			req := httptest.NewRequest(http.MethodGet, HealthPath, nil)
			req.Header.Set("Origin", tc.origin)
			rec = httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if got := rec.Header().Get("Access-Control-Allow-Origin"); got != tc.wantOrigin {
				t.Errorf("GET allowed origin = %q, want %q", got, tc.wantOrigin)
			}
			exposed := rec.Header().Get("Access-Control-Expose-Headers")
			if containsHeaderName(exposed, "Retry-After") != (tc.wantOrigin != "") {
				t.Errorf("GET exposed headers = %q for %s origin", exposed, tc.name)
			}
		})
	}
}

func containsHeaderName(value, name string) bool {
	return slices.ContainsFunc(strings.Split(value, ","), func(header string) bool {
		return strings.EqualFold(strings.TrimSpace(header), name)
	})
}

func TestRouterHealth(t *testing.T) {
	for _, tc := range []struct {
		name, postgres string
		err            error
		status         int
	}{
		{"healthy", "up", nil, http.StatusOK},
		{"unavailable", "down", errors.New("db down"), http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router := Router(Module{}, false, map[string]func(context.Context) error{
				"postgres": func(context.Context) error { return tc.err },
				"redis":    func(context.Context) error { return nil },
				"nats":     func(context.Context) error { return nil },
			})
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, HealthPath, nil))
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d", rec.Code, tc.status)
			}
			var body struct {
				Success bool              `json:"success"`
				Data    map[string]string `json:"data"`
				Error   struct {
					Code    string            `json:"code"`
					Details map[string]string `json:"details"`
				} `json:"error"`
			}
			if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body.Success != (tc.err == nil) {
				t.Errorf("success = %t, want %t", body.Success, tc.err == nil)
			}
			statuses := body.Data
			if tc.err != nil {
				if body.Error.Code != "SERVICE_UNAVAILABLE" {
					t.Errorf("error code = %q, want SERVICE_UNAVAILABLE", body.Error.Code)
				}
				statuses = body.Error.Details
			} else {
				checkHealthSchema(t, statuses)
			}
			for name, want := range map[string]string{"postgres": tc.postgres, "redis": "up", "nats": "up"} {
				if got := statuses[name]; got != want {
					t.Errorf("%s status = %q, want %q", name, got, want)
				}
			}
		})
	}
}

func checkHealthSchema(t *testing.T, statuses map[string]string) {
	t.Helper()
	raw, err := os.ReadFile("../../../docs/openapi/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Components struct {
			Schemas struct {
				HealthData struct {
					Required []string `yaml:"required"`
				} `yaml:"HealthData"`
			} `yaml:"schemas"`
		} `yaml:"components"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	got := doc.Components.Schemas.HealthData.Required
	slices.Sort(got)
	if want := slices.Sorted(maps.Keys(statuses)); !slices.Equal(got, want) {
		t.Errorf("HealthData required = %v, want %v", got, want)
	}
}

func TestServeReturnsBindError(t *testing.T) {
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	host, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if err := Serve(t.Context(), host, port, http.NotFoundHandler()); !errors.Is(err, syscall.EADDRINUSE) {
		t.Errorf("expected address in use, got %v", err)
	}
}

func TestServeReturnsNilOnStop(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Serve(ctx, "127.0.0.1", "0", http.NotFoundHandler()); err != nil {
		t.Errorf("expected normal shutdown, got %v", err)
	}
}
