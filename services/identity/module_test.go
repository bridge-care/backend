package identity

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/redis/go-redis/v9"

	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/servicehost"
	"github.com/bridge-care/backend/internal/platform/token"
	"github.com/bridge-care/backend/internal/platform/token/tokentest"
)

func TestIdentityRoutesWithUnavailableRedis(t *testing.T) {
	cache := redis.NewClient(&redis.Options{Addr: "127.0.0.1:28483"})
	if err := cache.Close(); err != nil {
		t.Fatal(err)
	}
	router := servicehost.Router(New(nil, cache, &config.Config{}, tokentest.NewSigner(t)), false, nil)
	for _, path := range []string{"/api/v1/auth/login", "/api/v1/auth/register/patient", "/api/v1/auth/register/provider", "/api/v1/auth/refresh", "/api/v1/uploads/documents"} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{`)))
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "Rate limiter temporarily unavailable") {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body.String())
		}
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, token.JWKSPath, nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "public, max-age=300" {
		t.Fatalf("unexpected public JWKS response: %d %v", rec.Code, rec.Header())
	}
}
