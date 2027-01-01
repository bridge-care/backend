package ordersaga

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/platform/events"
	"github.com/bridge-care/backend/internal/testutil"
)

func TestRefundLifecycle(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	for _, tc := range []struct {
		name                   string
		store                  Store
		initial, initialReason string
		early                  bool
		want, reason           string
		changes                int
	}{
		{"booking", Booking, "PENDING_PAYMENT", "", false, "REFUNDED", "GATEWAY_REFUND", 2},
		{"consultation", Consultation, "PENDING_PAYMENT", "", false, "REFUNDED", "GATEWAY_REFUND", 2},
		{"early_booking", Booking, "PENDING_PAYMENT", "", true, "REFUNDED", "GATEWAY_REFUND", 2},
		{"early_consultation", Consultation, "PENDING_PAYMENT", "", true, "REFUNDED", "GATEWAY_REFUND", 2},
		{"admin_booking", Booking, "REQUIRES_REFUND", "ORDER_CANCELLED", false, "REFUNDED", "ORDER_CANCELLED", 1},
		{"admin_consultation", Consultation, "REQUIRES_REFUND", "WAITING_ROOM_SLA", false, "REFUNDED", "WAITING_ROOM_SLA", 1},
		{"booking_started", Booking, "IN_SERVICE", "", false, "IN_SERVICE", "", 0},
		{"booking_completed", Booking, "COMPLETED", "", false, "COMPLETED", "", 0},
		{"consultation_started", Consultation, "ACTIVE", "", false, "ACTIVE", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			tx, err := env.PGPool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(ctx) }()
			id := uuid.New()
			insertRefundOrder(t, tx, tc.store, id, tc.initial, tc.initialReason)
			at := time.Now().UTC().Add(-11 * time.Minute).Truncate(time.Second)
			target := Target{OrderID: "ORDER-test", Type: tc.store.kind, Ref: id}
			changes := 0
			sub := tc.store.Subscription(func(_ context.Context, _ pgx.Tx, _ Order) error { changes++; return nil })
			apply := func(name string, data any) {
				t.Helper()
				body, err := json.Marshal(data)
				if err != nil {
					t.Fatal(err)
				}
				if err := sub.Handler(ctx, tx, events.Event{AggregateID: target.OrderID, Name: name, Data: body}); err != nil {
					t.Fatal(err)
				}
			}
			settlement := Settlement{Target: target, Amount: decimal.NewFromInt(100), At: at}
			refund := Refund{Target: target, Amount: settlement.Amount, At: at.Add(time.Minute)}
			if tc.early {
				apply(Refunded, refund)
				apply(Refunded, refund)
				apply(Closed, Closure{Target: target, Reason: "EXPIRED"})
				apply(Settled, settlement)
			} else {
				apply(Settled, settlement)
				apply(Refunded, refund)
				apply(Refunded, refund)
			}
			if tc.store == Consultation && tc.initial == "PENDING_PAYMENT" {
				if _, err := tx.Exec(ctx, `UPDATE consultations SET scheduled_start = $2 WHERE id = $1`, id, at); err != nil {
					t.Fatal(err)
				}
				reason := "WAITING_ROOM_SLA"
				ids, err := Consultation.ChangeDue(ctx, tx, `status = 'PAID_WAITING_DOCTOR'
					AND GREATEST(scheduled_start, paid_at) <= CURRENT_TIMESTAMP - INTERVAL '10 minutes'`, "REQUIRES_REFUND", &reason)
				if err != nil || len(ids) != 0 {
					t.Fatalf("waiting-room SLA must not change a refunded consultation: %v, %v", ids, err)
				}
			}
			o, err := tc.store.Read(ctx, tx, id)
			if err != nil || o.Status != tc.want || valueOrEmpty(o.RefundReason) != tc.reason || !paidEquals(o.PaidAt, at) || changes != tc.changes {
				t.Fatalf("status=%s reason=%q paid_at=%v changes=%d: %v", o.Status, valueOrEmpty(o.RefundReason), o.PaidAt, changes, err)
			}
		})
	}
}

func insertRefundOrder(t *testing.T, tx pgx.Tx, store Store, id uuid.UUID, status, reason string) {
	t.Helper()
	stmt := `INSERT INTO consultations (id, consultation_code, patient_id, doctor_id, price, status, refund_reason)
	 VALUES ($1, 'REFUND-C', $2, $3, 100, $4, NULLIF($5, ''))`
	if store == Booking {
		stmt = `INSERT INTO home_care_bookings (id, booking_code, patient_id, healthcare_provider_id, booking_period, service_address, service_latitude, service_longitude, base_price, total_price, status, refund_reason)
	 VALUES ($1, 'REFUND-B', $2, $3, tstzrange(now(), now() + interval '1 hour'), 'Jakarta', -6, 106, 100, 100, $4, NULLIF($5, ''))`
	}
	if _, err := tx.Exec(t.Context(), stmt, id, uuid.New(), uuid.New(), status, reason); err != nil {
		t.Fatal(err)
	}
}
