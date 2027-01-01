package e2e_test

import (
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/services/ambulance"
	"github.com/bridge-care/backend/services/payment"
)

func (f standaloneFixture) verifyAmbulance(t *testing.T) {
	endpoint := f.urls["ambulance"]
	legacy := splitPaymentFixture{apiURL: endpoint, payment: f.dbs["payment"], mono: &testutil.TestEnv{PGPool: f.dbs["ambulance"]}}
	arrived := arriveAmbulance(t, legacy, f.patient.AccessToken, f.admin.AccessToken)
	id := arrived.RequestID
	order, fare := waitAmbulanceBill(t, legacy, id)
	f.settleOrder(t, order, fare)
	f.waitProjection(t, "ambulance", `SELECT EXISTS (SELECT 1 FROM ambulance_requests WHERE id=$1 AND patient_id=$2 AND paid_at IS NOT NULL AND status='COMPLETED')`, id, f.patient.User.ID)
	f.waitProjection(t, "reporting", `SELECT EXISTS (SELECT 1 FROM reporting_orders WHERE order_ref=$1 AND order_type='AMBULANCE' AND status='COMPLETED')`, id)
	charge := decodeResponseData[payment.Payment](t, expectResponse(t, http.MethodGet, f.urls["payment"]+"/api/v1/payments/"+order, f.patient.AccessToken, "", nil, http.StatusOK))
	if charge.OrderID != order || charge.AmbulanceRequestID == nil || *charge.AmbulanceRequestID != id || charge.TransactionStatus != "SETTLEMENT" || !charge.GrossAmount.Equal(fare) {
		t.Fatalf("ambulance payment mismatch: %+v", charge)
	}
	type detail struct {
		RequestID uuid.UUID                       `json:"request_id"`
		Fleet     *ambulance.AssignedFleetDetails `json:"fleet"`
		Status    string                          `json:"status"`
	}
	request := decodeResponseData[detail](t, expectResponse(t, http.MethodGet, endpoint+"/api/v1/ambulance/requests/"+id.String(), f.patient.AccessToken, "", nil, http.StatusOK))
	if request.RequestID != id || request.Fleet == nil || request.Fleet.FleetID == uuid.Nil || request.Status != "COMPLETED" {
		t.Fatalf("ambulance detail mismatch: %+v", request)
	}
	f.checkNotifications(t, id, "ARRIVED_HOSPITAL")
	f.waitForAudit(t, "AMBULANCE_BILLED", order)
}
