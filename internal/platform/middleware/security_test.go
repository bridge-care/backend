package middleware

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bridge-care/backend/internal/testutil"
)

func TestSecurityHeadersAndMaxJSONBody(t *testing.T) {
	handler := SecurityHeaders(true)(MaxJSONBody(16)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.ReadAll(r.Body); err != nil {
			http.Error(w, "too large", http.StatusRequestEntityTooLarge)
			return
		}
		w.WriteHeader(http.StatusOK)
	})))

	req := httptest.NewRequest(http.MethodPost, "/api/v1/test", bytes.NewBufferString(`{"a":"12345678901234567890"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 on oversized JSON body, got %d", rec.Code)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Fatalf("missing security headers: %+v", rec.Header())
	}
	if rec.Header().Get("Strict-Transport-Security") == "" {
		t.Fatalf("expected HSTS header when secure env enabled")
	}
}

func TestRateLimitAndIdempotencyWithRedis(t *testing.T) {
	env := testutil.SetupTestEnv(t)

	rlHandler := RateLimit(env.RedisClient, RateLimitConfig{
		Name:   "test-login",
		Limit:  2,
		Window: time.Minute,
		ByMail: true,
	})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"email":"a@b.id"}`))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "10.0.0.1:1234"
		rec := httptest.NewRecorder()
		rlHandler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 on request %d, got %d", i+1, rec.Code)
		}
	}
	req3 := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"email":"a@b.id"}`))
	req3.Header.Set("Content-Type", "application/json")
	req3.RemoteAddr = "10.0.0.1:1234"
	rec3 := httptest.NewRecorder()
	rlHandler.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusTooManyRequests || rec3.Header().Get("Retry-After") == "" {
		t.Fatalf("expected 429 with Retry-After, got code=%d retry=%q", rec3.Code, rec3.Header().Get("Retry-After"))
	}

	var calls int32
	idemHandler := Idempotency(env.RedisClient, time.Minute)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))

	ctx := context.WithValue(context.Background(), UserContextKey, &UserClaims{UserID: "user-idem-1"})
	mkReq := func(body string, key string) *http.Request {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/bookings", strings.NewReader(body)).WithContext(ctx)
		req.Header.Set("Idempotency-Key", key)
		return req
	}

	r1 := httptest.NewRecorder()
	idemHandler.ServeHTTP(r1, mkReq(`{"x":1}`, "idem-key-01"))
	r2 := httptest.NewRecorder()
	idemHandler.ServeHTTP(r2, mkReq(`{"x":1}`, "idem-key-01"))
	if r1.Code != http.StatusCreated || r2.Code != http.StatusCreated || r2.Header().Get("X-Idempotency-Replayed") != "true" || atomic.LoadInt32(&calls) != 1 {
		t.Fatalf("expected idempotent replay with 1 call, r1=%d r2=%d replayed=%q calls=%d", r1.Code, r2.Code, r2.Header().Get("X-Idempotency-Replayed"), calls)
	}

	r3 := httptest.NewRecorder()
	idemHandler.ServeHTTP(r3, mkReq(`{"x":2}`, "idem-key-01"))
	if r3.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 payload mismatch, got %d", r3.Code)
	}

	rBad := httptest.NewRecorder()
	idemHandler.ServeHTTP(rBad, mkReq(`{"x":1}`, "bad key!"))
	if rBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 invalid idempotency key, got %d", rBad.Code)
	}
}
