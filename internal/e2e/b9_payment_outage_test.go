package e2e_test

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
)

func verifyB9PaymentOutage(t *testing.T, f b9Fixture) {
	t.Helper()
	uri := f.consultationURL + "/api/v1/consultations"
	expectB7(t, http.MethodPost, uri, "", "", f.request, http.StatusUnauthorized)
	expectB7(t, http.MethodPost, uri, f.bearer, uuid.NewString(), f.request, http.StatusServiceUnavailable)
	var cancelled int
	if err := f.mono.PGPool.QueryRow(t.Context(), `SELECT count(*) FROM consultations WHERE patient_id=$1 AND status='CANCELLED'`, f.patient).Scan(&cancelled); err != nil || cancelled != 1 {
		t.Fatalf("expected one cancelled consultation, got %d: %v", cancelled, err)
	}
}
