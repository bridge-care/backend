package servicehost

import (
	"context"
	"errors"
	"maps"
	"net"
	"net/http"
	"time"

	"github.com/bridge-care/backend/internal/platform/clientip"
	"github.com/bridge-care/backend/internal/platform/logger"
	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/platform/response"
	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
)

const HealthPath = "/api/v1/health"

func Router(module Module, secure bool, checks map[string]func(context.Context) error, extra ...func(http.Handler) http.Handler) http.Handler {
	if len(module.Checks) > 0 {
		combined := make(map[string]func(context.Context) error, len(checks)+len(module.Checks))
		maps.Copy(combined, checks)
		maps.Copy(combined, module.Checks)
		checks = combined
	}
	r := chi.NewRouter()
	r.Use(clientip.Middleware(module.TrustedProxies))
	r.Use(middleware.RequestID, middleware.SecurityHeaders(secure), middleware.MaxJSONBody(1<<20), middleware.Logger, chimiddleware.Recoverer)
	r.Use(extra...)
	r.Get(HealthPath, func(w http.ResponseWriter, req *http.Request) {
		ctx, cancel := context.WithTimeout(req.Context(), 2*time.Second)
		defer cancel()
		status := make(map[string]string, len(checks))
		unhealthy := false
		for name, check := range checks {
			status[name] = "up"
			if check(ctx) != nil {
				status[name] = "down"
				unhealthy = true
			}
		}
		if unhealthy {
			response.Error(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "One or more core dependencies are unavailable", status)
			return
		}
		response.Success(w, http.StatusOK, "Bridge Care service is healthy", status)
	})
	if module.Routes != nil {
		module.Routes(r)
	}
	return r
}

func Serve(ctx context.Context, host, port string, handler http.Handler) error {
	addr := net.JoinHostPort(host, port)
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		logger.Error("listen and serve error", "error", err.Error())
		return err
	}
	server := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	listenDone := make(chan error, 1)
	logger.Info("bridge care HTTP server listening", "addr", addr)
	go func() { listenDone <- server.Serve(listener) }()

	var serveErr error
	select {
	case serveErr = <-listenDone:
	case <-ctx.Done():
	}
	logger.Info("shutting down bridge care HTTP server...")

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		logger.Error("server forced to shutdown", "error", err.Error())
		_ = server.Close()
	}
	if serveErr == nil {
		serveErr = <-listenDone
	}
	if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
		logger.Error("listen and serve error", "error", serveErr.Error())
		return serveErr
	}
	logger.Info("bridge care HTTP server exited gracefully")
	return nil
}
