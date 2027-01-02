package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/servicehost"
)

func TestIdentitySwaggerRoutes(t *testing.T) {
	t.Chdir("../../..")
	cfg := &config.Config{AppEnv: "test", UploadsDir: t.TempDir(), SwaggerEnabled: true}
	enabled := servicehost.Router(wireIdentity(nil, nil, cfg), false, nil)
	cfg.SwaggerEnabled = false
	disabled := servicehost.Router(wireIdentity(nil, nil, cfg), false, nil)

	for _, tc := range []struct {
		path        string
		status      int
		header      string
		headerValue string
		body        string
	}{
		{path: "/swagger", status: http.StatusMovedPermanently, header: "Location", headerValue: "/swagger/index.html"},
		{path: "/swagger/openapi.yaml", status: http.StatusOK, header: "Content-Type", headerValue: "application/yaml; charset=utf-8", body: "openapi: 3.1.0"},
		{path: "/swagger/index.html", status: http.StatusOK, body: `url: "\/swagger\/openapi.yaml"`},
	} {
		t.Run(tc.path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			enabled.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
			if rec.Code != tc.status {
				t.Fatalf("enabled status = %d, want %d", rec.Code, tc.status)
			}
			if tc.header != "" && rec.Header().Get(tc.header) != tc.headerValue {
				t.Errorf("%s = %q, want %q", tc.header, rec.Header().Get(tc.header), tc.headerValue)
			}
			if !strings.Contains(rec.Body.String(), tc.body) {
				t.Errorf("response body does not contain %q", tc.body)
			}

			rec = httptest.NewRecorder()
			disabled.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
			if rec.Code != http.StatusNotFound {
				t.Errorf("disabled status = %d, want %d", rec.Code, http.StatusNotFound)
			}
		})
	}
	rec := httptest.NewRecorder()
	disabled.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/swagger/", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("disabled /swagger/ status = %d, want %d", rec.Code, http.StatusNotFound)
	}
}
