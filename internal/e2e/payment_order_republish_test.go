package e2e_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/ordersaga"
)

func (f standaloneFixture) verifyOrderReplay(t *testing.T) {
	t.Helper()
	orders := []struct {
		service, kind, status, insert string
	}{
		{"booking", ordersaga.BookingType, "CONFIRMED", `INSERT INTO home_care_bookings (id,booking_code,patient_id,healthcare_provider_id,booking_period,service_address,service_latitude,service_longitude,base_price,total_price,status)
		 VALUES ($1,'REPLAY-ORDER',$2,$3,tstzrange(now(),now()+interval '1 hour','[)'),'Jakarta',-6.2,106.8,100000,100000,'CONFIRMED')`},
		{"consultation", ordersaga.ConsultationType, "REQUIRES_REFUND", `INSERT INTO consultations (id,consultation_code,patient_id,doctor_id,price,max_duration_seconds,status)
		 VALUES ($1,'REPLAY-ORDER',$2,$3,150000,1800,'REQUIRES_REFUND')`},
		{"ambulance", ordersaga.AmbulanceType, "COMPLETED", `INSERT INTO ambulance_requests (id,request_code,patient_id,pickup_address,pickup_latitude,pickup_longitude,status,total_fare)
		 VALUES ($1,'REPLAY-ORDER',$2,'Jakarta',-6.2,106.8,'COMPLETED',180000)`},
	}
	refs := make([]uuid.UUID, len(orders))
	for i, order := range orders {
		refs[i] = uuid.New()
		args := []any{refs[i], f.other.User.ID}
		switch order.service {
		case "booking":
			args = append(args, sagaProvider)
		case "consultation":
			args = append(args, *f.doctor.User.ProviderID)
		}
		if _, err := f.dbs[order.service].Exec(t.Context(), order.insert, args...); err != nil {
			t.Fatal(err)
		}
	}
	payment := f.dbs["payment"]
	var before int
	if err := payment.QueryRow(t.Context(), `SELECT count(*) FROM payment_orders`).Scan(&before); err != nil || before != 0 {
		t.Fatalf("expected empty payment projection, got %d: %v", before, err)
	}
	for i, order := range orders {
		if out, err := f.orderReplay[order.service](t.Context()); err != nil {
			t.Fatalf("republish %s: %v: %s", order.service, err, out)
		}
		f.orderService(order.service).waitProjection(t, order.kind, refs[i], order.status)
	}
	var unchanged bool
	if err := payment.QueryRow(t.Context(), `SELECT NOT EXISTS (SELECT 1 FROM payments) AND NOT EXISTS (SELECT 1 FROM financial_ledger_entries) AND NOT EXISTS (SELECT 1 FROM outbox WHERE source='payment')`).Scan(&unchanged); err != nil || !unchanged {
		t.Fatalf("order replay wrote financial data: %v", err)
	}
}
