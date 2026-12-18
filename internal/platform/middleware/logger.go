package middleware

import (
	"bufio"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/bridge-care/backend/internal/platform/logger"
)

type statusRecorder struct {
	http.ResponseWriter
	statusCode int
}

func (rec *statusRecorder) WriteHeader(code int) {
	rec.statusCode = code
	rec.ResponseWriter.WriteHeader(code)
}

func (rec *statusRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hj, ok := rec.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("response writer does not support hijacking")
	}
	return hj.Hijack()
}

func (rec *statusRecorder) Flush() {
	if fl, ok := rec.ResponseWriter.(http.Flusher); ok {
		fl.Flush()
	}
}

func (rec *statusRecorder) Unwrap() http.ResponseWriter {
	return rec.ResponseWriter
}

func Logger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		recorder := &statusRecorder{
			ResponseWriter: w,
			statusCode:     http.StatusOK,
		}

		next.ServeHTTP(recorder, r)

		duration := time.Since(start)
		log := logger.FromContext(r.Context())

		attrs := []slog.Attr{
			slog.String("http_method", r.Method),
			slog.String("path", r.URL.Path),
			slog.Int("status", recorder.statusCode),
			slog.Int64("duration_ms", duration.Milliseconds()),
			slog.String("remote_addr", r.RemoteAddr),
		}

		if claims, ok := GetUserClaims(r.Context()); ok {
			attrs = append(attrs, slog.String("user_id", claims.UserID), slog.String("role", claims.Role))
		}

		if recorder.statusCode >= http.StatusInternalServerError {
			log.LogAttrs(r.Context(), slog.LevelError, "http_request_completed", attrs...)
		} else if recorder.statusCode >= http.StatusBadRequest {
			log.LogAttrs(r.Context(), slog.LevelWarn, "http_request_completed", attrs...)
		} else {
			log.LogAttrs(r.Context(), slog.LevelInfo, "http_request_completed", attrs...)
		}
	})
}
