package e2e_test

import (
	"net/http"
	"testing"
)

func TestB7SplitLoginTokenWorksThroughPaymentJWKS(t *testing.T) {
	f := setupB7(t)
	f.startPayment()
	uri := f.paymentURL + "/api/v1/payments"
	expectB7(t, http.MethodGet, uri, "", "", nil, http.StatusUnauthorized)
	bearer := f.login(t, b7PatientEmail)
	expectB7(t, http.MethodGet, uri, bearer, "", nil, http.StatusOK)
	expectB7(t, http.MethodGet, f.paymentURL+"/api/v1/admin/ledger-entries", bearer, "", nil, http.StatusForbidden)
}
