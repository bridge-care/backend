package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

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
