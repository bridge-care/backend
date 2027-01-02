package e2e_test

import (
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/ordersaga"
	"github.com/bridge-care/backend/services/payment"
)

func TestAmbulanceServiceSettledFareMismatchRequiresRefund(t *testing.T) {
	f := setupAmbulanceService(t)
	f.startPayment()
	arrival := arriveAmbulance(t, f.orderServiceFixture, f.patient, f.admin)
	order, amount := waitAmbulanceBill(t, f.orderServiceFixture, arrival.RequestID)
	if _, err := f.owner.PGPool.Exec(t.Context(), `UPDATE ambulance_requests SET total_fare=total_fare+1 WHERE id=$1`, arrival.RequestID); err != nil {
		t.Fatal(err)
	}
	f.settle(t, order, amount)
	f.waitOrder(t, ordersaga.Ambulance, arrival.RequestID, "REQUIRES_REFUND")
	f.waitProjection(t, ordersaga.AmbulanceType, arrival.RequestID, "REQUIRES_REFUND")
	uri := f.paymentURL + "/api/v1/admin/refunds"
	payload := payment.ProcessRefundRequest{OrderID: order, Reason: "Refund after fare changes"}
	key := uuid.NewString()
	for range 2 {
		expectResponse(t, http.MethodPost, uri, f.admin, key, payload, http.StatusOK)
	}
	f.waitOrder(t, ordersaga.Ambulance, arrival.RequestID, "REFUNDED")
	f.waitProjection(t, ordersaga.AmbulanceType, arrival.RequestID, "REFUNDED")
	var balanced bool
	if err := f.payment.QueryRow(t.Context(), `SELECT count(*) FILTER (WHERE entry_type='CREDIT')=1
	 AND count(*) FILTER (WHERE entry_type='DEBIT')=1 AND sum(CASE WHEN entry_type='CREDIT' THEN amount ELSE -amount END)=0
	 FROM financial_ledger_entries WHERE order_id=$1`, order).Scan(&balanced); err != nil || !balanced {
		t.Fatalf("credit and debit mismatch: %v", err)
	}
	expectResponse(t, http.MethodGet, f.paymentURL+"/api/v1/admin/ledger-entries", f.admin, "", nil, http.StatusOK)
}
