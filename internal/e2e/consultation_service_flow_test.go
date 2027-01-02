package e2e_test

import (
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/ordersaga"
	"github.com/bridge-care/backend/services/consultation"
	"github.com/bridge-care/backend/services/payment"
)

func TestConsultationServiceFlow(t *testing.T) {
	f := setupConsultationService(t)
	t.Run("payment_unavailable", func(t *testing.T) { verifyConsultationPaymentOutage(t, f) })
	t.Run("settlement_and_refund", func(t *testing.T) { verifyConsultationRefund(t, f) })
}

func verifyConsultationRefund(t *testing.T, f consultationServiceFixture) {
	t.Helper()
	f.startPayment()
	uri := f.consultationURL + "/api/v1/consultations"
	key := uuid.NewString()
	first := decodeResponseData[consultation.CreateConsultationResponse](t, expectResponse(t, http.MethodPost, uri, f.bearer, key, f.request, http.StatusCreated))
	second := decodeResponseData[consultation.CreateConsultationResponse](t, expectResponse(t, http.MethodPost, uri, f.bearer, key, f.request, http.StatusCreated))
	if first.ConsultationID != second.ConsultationID || first.PaymentDetails.OrderID != second.PaymentDetails.OrderID {
		t.Fatal("idempotent create returned a different consultation or payment")
	}
	orderID := first.PaymentDetails.OrderID
	id := first.ConsultationID
	f.settle(t, orderID, first.Price)
	f.waitOrder(t, ordersaga.Consultation, id, "PAID_WAITING_DOCTOR")
	f.stopConsultation()
	if _, err := f.owner.PGPool.Exec(t.Context(), `UPDATE consultations SET scheduled_start=now()-interval '12 minutes',paid_at=now()-interval '11 minutes' WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	f.startConsultation()
	f.waitOrder(t, ordersaga.Consultation, id, "REQUIRES_REFUND")
	f.waitProjection(t, "CONSULTATION", id, "REQUIRES_REFUND")
	payload := payment.ProcessRefundRequest{OrderID: orderID, Reason: "Refund after waiting room SLA"}
	key = uuid.NewString()
	for range 2 {
		expectResponse(t, http.MethodPost, f.paymentURL+"/api/v1/admin/refunds", f.admin, key, payload, http.StatusOK)
	}
	f.waitOrder(t, ordersaga.Consultation, id, "REFUNDED")
	f.waitProjection(t, "CONSULTATION", id, "REFUNDED")
	if _, err := f.payment.Exec(t.Context(), `DELETE FROM payment_orders WHERE order_type='CONSULTATION' AND order_ref=$1`, id); err != nil {
		t.Fatal(err)
	}
	if out, err := f.republish(t.Context()); err != nil {
		t.Fatalf("republish consultation: %v: %s", err, out)
	}
	f.waitProjection(t, "CONSULTATION", id, "REFUNDED")
	var balanced bool
	if err := f.payment.QueryRow(t.Context(), `SELECT count(*) FILTER (WHERE entry_type='CREDIT')=1
	 AND count(*) FILTER (WHERE entry_type='DEBIT')=1 AND sum(CASE WHEN entry_type='CREDIT' THEN amount ELSE -amount END)=0
	 FROM financial_ledger_entries WHERE order_id=$1`, orderID).Scan(&balanced); err != nil || !balanced {
		t.Fatalf("credit and debit do not match: %v", err)
	}
}
