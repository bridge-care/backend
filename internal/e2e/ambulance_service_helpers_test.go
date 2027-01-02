package e2e_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/services/ambulance"
)

func arriveAmbulance(t *testing.T, f orderServiceFixture, patient, admin string) ambulance.UpdateStatusResponse {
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

func waitAmbulanceBill(t *testing.T, f orderServiceFixture, ref uuid.UUID) (string, decimal.Decimal) {
	t.Helper()
	var order string
	var amount decimal.Decimal
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		var issued bool
		if err := f.owner.PGPool.QueryRow(ctx, `SELECT billing_status='ISSUED' FROM ambulance_requests WHERE id=$1`, ref).Scan(&issued); err != nil || !issued {
			return false, err
		}
		err := f.payment.QueryRow(ctx, `SELECT order_id,gross_amount FROM payments WHERE ambulance_request_id=$1 AND payment_token IS NOT NULL`, ref).Scan(&order, &amount)
		return err == nil, err
	})
	return order, amount
}
