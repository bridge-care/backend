package response

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSuccessResponseIncludesMeta(t *testing.T) {
	rec := httptest.NewRecorder()
	rec.Header().Set("X-Request-ID", "req-test-123")
	Success(rec, http.StatusOK, "Request successful", map[string]string{"foo": "bar"})

	if rec.Code != http.StatusOK {
		t.Fatalf("expected code %d, got %d", http.StatusOK, rec.Code)
	}

	var raw struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
		Meta    Meta   `json:"meta"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&raw); err != nil {
		t.Fatalf("failed to decode body: %v", err)
	}

	if !raw.Success {
		t.Fatalf("expected success true")
	}
	if raw.Message != "Request successful" {
		t.Fatalf("unexpected message: %s", raw.Message)
	}
	if raw.Meta.RequestID != "req-test-123" {
		t.Fatalf("expected request_id req-test-123, got %s", raw.Meta.RequestID)
	}
	if _, err := time.Parse(time.RFC3339, raw.Meta.Timestamp); err != nil {
		t.Fatalf("expected valid RFC3339 timestamp, got %q: %v", raw.Meta.Timestamp, err)
	}
}

func TestSuccessPaginatedIncludesPaginationAndMeta(t *testing.T) {
	rec := httptest.NewRecorder()
	rec.Header().Set("X-Request-ID", "req-page-01")
	SuccessPaginated(rec, http.StatusOK, "Items retrieved", []string{"a"}, 2, 10, 25)

	var raw struct {
		Success bool           `json:"success"`
		Meta    PaginationMeta `json:"meta"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&raw); err != nil {
		t.Fatalf("failed to decode body: %v", err)
	}

	if raw.Meta.Page != 2 || raw.Meta.Limit != 10 || raw.Meta.TotalRecords != 25 || raw.Meta.TotalPages != 3 {
		t.Fatalf("unexpected pagination meta: %+v", raw.Meta)
	}
	if raw.Meta.RequestID != "req-page-01" {
		t.Fatalf("expected request_id req-page-01, got %s", raw.Meta.RequestID)
	}
	if _, err := time.Parse(time.RFC3339, raw.Meta.Timestamp); err != nil {
		t.Fatalf("expected valid RFC3339 timestamp, got %q", raw.Meta.Timestamp)
	}
}

func TestErrorResponseIncludesMeta(t *testing.T) {
	rec := httptest.NewRecorder()
	rec.Header().Set("X-Request-ID", "req-err-01")
	Error(rec, http.StatusBadRequest, "BAD_REQUEST", "Invalid input", []string{"error1"})

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected code %d, got %d", http.StatusBadRequest, rec.Code)
	}

	var raw struct {
		Success bool        `json:"success"`
		Error   ErrorDetail `json:"error"`
		Meta    Meta        `json:"meta"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&raw); err != nil {
		t.Fatalf("failed to decode body: %v", err)
	}

	if raw.Success {
		t.Fatalf("expected success false")
	}
	if raw.Error.Code != "BAD_REQUEST" {
		t.Fatalf("unexpected code: %s", raw.Error.Code)
	}
	if raw.Meta.RequestID != "req-err-01" {
		t.Fatalf("expected request_id req-err-01, got %s", raw.Meta.RequestID)
	}
	if _, err := time.Parse(time.RFC3339, raw.Meta.Timestamp); err != nil {
		t.Fatalf("expected valid RFC3339 timestamp, got %q", raw.Meta.Timestamp)
	}
}

func TestSuccessWithMetaAndExactPagination(t *testing.T) {
	rec := httptest.NewRecorder()
	SuccessWithMeta(rec, http.StatusCreated, "Created", map[string]string{"id": "1"}, map[string]any{"custom": true})
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d", rec.Code)
	}

	pageRec := httptest.NewRecorder()
	SuccessPaginated(pageRec, http.StatusOK, "Empty", []string{}, 1, 0, 20)
	var raw struct {
		Meta PaginationMeta `json:"meta"`
	}
	if err := json.NewDecoder(pageRec.Body).Decode(&raw); err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if raw.Meta.Limit != 20 || raw.Meta.TotalPages != 1 {
		t.Fatalf("unexpected fallback limit/totalPages: %+v", raw.Meta)
	}
}

func TestSuccessCursorIncludesCursorMeta(t *testing.T) {
	rec := httptest.NewRecorder()
	rec.Header().Set("X-Request-ID", "req-cursor-01")
	SuccessCursor(rec, http.StatusOK, "Cursor items", []string{"x"}, 0, "abc-cursor", true)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var raw struct {
		Success bool       `json:"success"`
		Meta    CursorMeta `json:"meta"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&raw); err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if !raw.Success || raw.Meta.Limit != 20 || raw.Meta.NextCursor != "abc-cursor" || !raw.Meta.HasMore || raw.Meta.RequestID != "req-cursor-01" {
		t.Fatalf("unexpected cursor meta: %+v", raw.Meta)
	}

	nilMetaRec := httptest.NewRecorder()
	SuccessWithMeta(nilMetaRec, http.StatusOK, "Default meta", nil, nil)
	if nilMetaRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on nil meta, got %d", nilMetaRec.Code)
	}
}
