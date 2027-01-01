package e2e_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/platform/ordersaga"
	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/services/ambulance"
)

func arriveAmbulance(t *testing.T, f splitPaymentFixture, patient, admin string) ambulance.UpdateStatusResponse {
	t.Helper()
	lat, lon := -6.2, 106.85
	data := expectResponse(t, http.MethodPost, f.apiURL+"/api/v1/ambulance/requests", patient, "", ambulance.CreateAmbulanceRequest{
		PickupAddress: "Jakarta", PickupLatitude: -6.1912, PickupLongitude: 106.8415,
		DestinationHospitalName: "Test Hospital", DestinationLatitude: &lat, DestinationLongitude: &lon,
	}, http.StatusCreated)
	request := decodeResponseData[ambulance.CreateAmbulanceResponse](t, data)
	if request.Status != "FLEET_ASSIGNED" {
		t.Fatalf("ambulance not assigned: %s", request.Status)
	}
	uri := f.apiURL + "/api/v1/ambulance/requests/" + request.RequestID.String() + "/status"
	for _, status := range []string{"EN_ROUTE_PICKUP", "ON_SCENE", "EN_ROUTE_HOSPITAL", "ARRIVED_HOSPITAL"} {
		data = expectResponse(t, http.MethodPatch, uri, admin, "", ambulance.UpdateStatusRequest{Status: status}, http.StatusOK)
	}
	return decodeResponseData[ambulance.UpdateStatusResponse](t, data)
}

func TestSplitPaymentAmbulanceRetriesAfterOutageAndRefundsFareMismatch(t *testing.T) {
	f := setupSplitPayment(t)
	stop := f.startPayment()
	admin, patient := f.login(t, fixtureAdminEmail), f.login(t, fixturePatientEmail)
	stop()
	arrival := arriveAmbulance(t, f, patient, admin)
	if arrival.PaymentDetails != nil {
		t.Fatal("arrival returned an invoice while payment was down")
	}
	var pending bool
	if err := f.mono.PGPool.QueryRow(t.Context(), `SELECT billing_status='PENDING' AND billing_next_attempt_at IS NOT NULL FROM ambulance_requests WHERE id=$1`, arrival.RequestID).Scan(&pending); err != nil || !pending {
		t.Fatalf("no pending ambulance bill after payment outage: %v", err)
	}
	f.startPayment()
	order, amount := waitAmbulanceBill(t, f, arrival.RequestID)
	f.settle(t, order, amount)
	f.waitOrder(t, ordersaga.Ambulance, arrival.RequestID, "COMPLETED")

	second := arriveAmbulance(t, f, patient, admin)
	order, amount = waitAmbulanceBill(t, f, second.RequestID)
	if _, err := f.mono.PGPool.Exec(t.Context(), `UPDATE ambulance_requests SET total_fare=total_fare+1 WHERE id=$1`, second.RequestID); err != nil {
		t.Fatal(err)
	}
	f.settle(t, order, amount)
	f.refund(t, order, "AMBULANCE", ordersaga.Ambulance, second.RequestID)
}

func waitAmbulanceBill(t *testing.T, f splitPaymentFixture, ref uuid.UUID) (string, decimal.Decimal) {
	t.Helper()
	var order string
	var amount decimal.Decimal
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		var issued bool
		if err := f.mono.PGPool.QueryRow(ctx, `SELECT billing_status='ISSUED' FROM ambulance_requests WHERE id=$1`, ref).Scan(&issued); err != nil || !issued {
			return false, err
		}
		err := f.payment.QueryRow(ctx, `SELECT order_id,gross_amount FROM payments WHERE ambulance_request_id=$1 AND payment_token IS NOT NULL`, ref).Scan(&order, &amount)
		return err == nil, err
	})
	return order, amount
}
