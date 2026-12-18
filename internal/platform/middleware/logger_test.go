package middleware

import (
	"bufio"
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type hijackableRecorder struct {
	*httptest.ResponseRecorder
	hijacked bool
	flushed  bool
}

func (h *hijackableRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h.hijacked = true
	return nil, nil, nil
}

func (h *hijackableRecorder) Flush() {
	h.flushed = true
}

func TestRequestIDMiddleware(t *testing.T) {
	var seenID string
	handler := RequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenID = w.Header().Get("X-Request-ID")
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if seenID == "" {
		t.Fatalf("expected generated X-Request-ID header")
	}

	reqCustom := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	reqCustom.Header.Set("X-Request-ID", "custom-req-id-123")
	recCustom := httptest.NewRecorder()
	handler.ServeHTTP(recCustom, reqCustom)
	if recCustom.Header().Get("X-Request-ID") != "custom-req-id-123" {
		t.Fatalf("expected preserved X-Request-ID, got %s", recCustom.Header().Get("X-Request-ID"))
	}
}

func TestLoggerMiddlewareAndHijackerSupport(t *testing.T) {
	codes := []int{http.StatusOK, http.StatusBadRequest, http.StatusInternalServerError}
	for _, code := range codes {
		h := Logger(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(code)
		}))
		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		ctx := context.WithValue(req.Context(), UserContextKey, &UserClaims{UserID: "u-1", Role: "PATIENT"})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req.WithContext(ctx))
		if rec.Code != code {
			t.Fatalf("expected code %d, got %d", code, rec.Code)
		}
	}

	nonHijack := &statusRecorder{ResponseWriter: httptest.NewRecorder(), statusCode: http.StatusOK}
	if _, _, err := nonHijack.Hijack(); err == nil || !strings.Contains(err.Error(), "hijacking") {
		t.Fatalf("expected hijack unsupported error, got %v", err)
	}
	nonHijack.Flush()
	if nonHijack.Unwrap() == nil {
		t.Fatalf("expected non-nil Unwrap")
	}

	base := &hijackableRecorder{ResponseRecorder: httptest.NewRecorder()}
	sr := &statusRecorder{ResponseWriter: base, statusCode: http.StatusOK}
	if _, _, err := sr.Hijack(); err != nil {
		t.Fatalf("unexpected hijack error: %v", err)
	}
	sr.Flush()
	if !base.hijacked || !base.flushed {
		t.Fatalf("expected hijacked and flushed flags to be true")
	}
	var _ = bytes.Buffer{}
}
