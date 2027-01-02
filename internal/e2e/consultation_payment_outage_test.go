package e2e_test

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
)

func verifyConsultationPaymentOutage(t *testing.T, f consultationServiceFixture) {
	t.Helper()
	uri := f.consultationURL + "/api/v1/consultations"
	expectResponse(t, http.MethodPost, uri, "", "", f.request, http.StatusUnauthorized)
	expectResponse(t, http.MethodPost, uri, f.bearer, uuid.NewString(), f.request, http.StatusServiceUnavailable)
	var cancelled int
	if err := f.owner.PGPool.QueryRow(t.Context(), `SELECT count(*) FROM consultations WHERE patient_id=$1 AND status='CANCELLED'`, f.patient).Scan(&cancelled); err != nil || cancelled != 1 {
		t.Fatalf("expected one cancelled consultation, got %d: %v", cancelled, err)
	}
}
