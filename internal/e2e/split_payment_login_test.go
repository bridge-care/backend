package e2e_test

import (
	"net/http"
	"testing"
)

func TestSplitPaymentAcceptsLoginTokenThroughJWKS(t *testing.T) {
	f := setupSplitPayment(t)
	f.startPayment()
	uri := f.paymentURL + "/api/v1/payments"
	expectResponse(t, http.MethodGet, uri, "", "", nil, http.StatusUnauthorized)
	bearer := f.login(t, fixturePatientEmail)
	expectResponse(t, http.MethodGet, uri, bearer, "", nil, http.StatusOK)
	expectResponse(t, http.MethodGet, f.paymentURL+"/api/v1/admin/ledger-entries", bearer, "", nil, http.StatusForbidden)
}
