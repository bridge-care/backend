package e2e_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/ordersaga"
	"github.com/bridge-care/backend/services/ambulance"
)

func TestB8AmbulanceBillsOnceAfterPaymentOutage(t *testing.T) {
	f := setupB8(t)
	stop := f.startPayment()
	stop()
	arrival := arriveB7Ambulance(t, f.b7Fixture, f.patient, f.admin)
	if arrival.PaymentDetails != nil {
		t.Fatal("arrival returned an invoice while payment was down")
	}
	var pending bool
	if err := f.mono.PGPool.QueryRow(t.Context(), `SELECT billing_status='PENDING' AND billing_next_attempt_at IS NOT NULL FROM ambulance_requests WHERE id=$1`, arrival.RequestID).Scan(&pending); err != nil || !pending {
		t.Fatalf("no pending bill after payment outage: %v", err)
	}
	f.startPayment()
	order, amount := waitB7AmbulanceBill(t, f.b7Fixture, arrival.RequestID)
	if !amount.Equal(arrival.TotalFare) {
		t.Fatalf("issued amount %s differs from fare %s", amount, arrival.TotalFare)
	}
	for range 2 {
		f.settle(t, order, amount)
	}
	f.waitOrder(t, ordersaga.Ambulance, arrival.RequestID, "COMPLETED")
	f.waitProjection(t, ordersaga.AmbulanceType, arrival.RequestID, "COMPLETED")
	var payments, credits int
	if err := f.payment.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM payments WHERE ambulance_request_id=$1),
	 (SELECT count(*) FROM financial_ledger_entries WHERE order_id=$2 AND entry_type='CREDIT')`, arrival.RequestID, order).Scan(&payments, &credits); err != nil || payments != 1 || credits != 1 {
		t.Fatalf("payments=%d credits=%d error=%v", payments, credits, err)
	}
}

func createB8Ambulance(t *testing.T, f b8Fixture) ambulance.CreateAmbulanceResponse {
	t.Helper()
	body := ambulance.CreateAmbulanceRequest{PickupAddress: "Jakarta", PickupLatitude: -6.1912, PickupLongitude: 106.8415}
	uri := f.apiURL + "/api/v1/ambulance/requests"
	expectB7(t, http.MethodPost, uri, "", "", body, http.StatusUnauthorized)
	key := uuid.NewString()
	first := dataB7[ambulance.CreateAmbulanceResponse](t, expectB7(t, http.MethodPost, uri, f.patient, key, body, http.StatusCreated))
	second := dataB7[ambulance.CreateAmbulanceResponse](t, expectB7(t, http.MethodPost, uri, f.patient, key, body, http.StatusCreated))
	if first.RequestID != second.RequestID || first.Status != "FLEET_ASSIGNED" {
		t.Fatalf("idempotent dispatch failed: %+v %+v", first, second)
	}
	body.PickupAddress = "Different address"
	expectB7(t, http.MethodPost, uri, f.patient, key, body, http.StatusUnprocessableEntity)
	body.PickupAddress = strings.Repeat("x", 1<<20)
	expectB7(t, http.MethodPost, uri, f.patient, uuid.NewString(), body, http.StatusRequestEntityTooLarge)
	return first
}
