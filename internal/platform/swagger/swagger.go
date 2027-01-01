package swagger

import (
	"net/http"
	"os"

	"github.com/go-chi/chi/v5"
	httpSwagger "github.com/swaggo/http-swagger/v2"

	"github.com/bridge-care/backend/internal/platform/response"
)

func RegisterRoutes(r chi.Router, enabled bool) {
	if !enabled {
		return
	}
	r.Get("/swagger/openapi.yaml", func(w http.ResponseWriter, r *http.Request) {
		specPath := resolveOpenAPIPath()
		if specPath == "" {
			response.Error(w, http.StatusNotFound, "OPENAPI_SPEC_NOT_FOUND", "OpenAPI specification file not found", nil)
			return
		}
		w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
		http.ServeFile(w, r, specPath)
	})
	r.Get("/swagger", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/swagger/index.html", http.StatusMovedPermanently)
	})
	r.Get("/swagger/*", httpSwagger.Handler(httpSwagger.URL("/swagger/openapi.yaml")))
}

func resolveOpenAPIPath() string {
	candidates := []string{
		"docs/openapi/openapi.yaml",
		"../../docs/openapi/openapi.yaml",
	}
	for _, path := range candidates {
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}
	return ""
}
