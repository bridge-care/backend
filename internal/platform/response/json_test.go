package response

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSuccessResponse(t *testing.T) {
	rec := httptest.NewRecorder()
	Success(rec, http.StatusOK, "Request successful", map[string]string{"foo": "bar"})

	if rec.Code != http.StatusOK {
		t.Fatalf("expected code %d, got %d", http.StatusOK, rec.Code)
	}

	var env SuccessEnvelope
	if err := json.NewDecoder(rec.Body).Decode(&env); err != nil {
		t.Fatalf("failed to decode body: %v", err)
	}

	if !env.Success {
		t.Fatalf("expected success true")
	}
	if env.Message != "Request successful" {
		t.Fatalf("unexpected message: %s", env.Message)
	}
}

func TestErrorResponse(t *testing.T) {
	rec := httptest.NewRecorder()
	Error(rec, http.StatusBadRequest, "BAD_REQUEST", "Invalid input", []string{"error1"})

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected code %d, got %d", http.StatusBadRequest, rec.Code)
	}

	var env ErrorEnvelope
	if err := json.NewDecoder(rec.Body).Decode(&env); err != nil {
		t.Fatalf("failed to decode body: %v", err)
	}

	if env.Success {
		t.Fatalf("expected success false")
	}
	if env.Error.Code != "BAD_REQUEST" {
		t.Fatalf("unexpected code: %s", env.Error.Code)
	}
}
