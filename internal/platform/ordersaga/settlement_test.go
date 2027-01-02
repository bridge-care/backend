package ordersaga

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/platform/events"
	"github.com/bridge-care/backend/internal/testutil"
)

func TestSettlementHandlesEveryOrderStatus(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	if err := database.SeedAll(t.Context(), env.PGPool); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		store  Store
		insert string
		want   map[string]string
	}{
		{Booking, `INSERT INTO home_care_bookings (id, booking_code, patient_id, healthcare_provider_id, booking_period, service_address, service_latitude, service_longitude, base_price, total_price, status)
			VALUES ($1, 'SAGA-B', '60000000-0000-0000-0000-000000000006', '31000000-0000-0000-0000-000000000003', tstzrange(now(), now() + interval '1 hour'), 'Jakarta', -6, 106, 100, 100, $2::booking_status_enum)`,
			map[string]string{"CREATED": "ORDER_NOT_PAYABLE", "PENDING_PAYMENT": "CONFIRMED", "CONFIRMED": "CONFIRMED", "IN_TRANSIT": "IN_TRANSIT", "IN_SERVICE": "IN_SERVICE", "COMPLETED": "COMPLETED", "CANCELLED": "ORDER_NOT_PAYABLE", "EXPIRED": "ORDER_NOT_PAYABLE", "REQUIRES_REFUND": "REQUIRES_REFUND", "REFUNDED": "REFUNDED"}},
		{Consultation, `INSERT INTO consultations (id, consultation_code, patient_id, doctor_id, price, status)
			VALUES ($1, 'SAGA-C', '60000000-0000-0000-0000-000000000006', '21000000-0000-0000-0000-000000000002', 100, $2::consultation_status_enum)`,
			map[string]string{"PENDING_PAYMENT": "PAID_WAITING_DOCTOR", "PAID_WAITING_DOCTOR": "PAID_WAITING_DOCTOR", "ACTIVE": "ACTIVE", "CONSULTATION_ENDED": "CONSULTATION_ENDED", "SUMMARY_FILED": "SUMMARY_FILED", "CANCELLED": "ORDER_NOT_PAYABLE", "EXPIRED": "ORDER_NOT_PAYABLE", "REQUIRES_REFUND": "REQUIRES_REFUND", "REFUNDED": "REFUNDED"}},
		{Ambulance, `INSERT INTO ambulance_requests (id, request_code, patient_id, pickup_address, pickup_latitude, pickup_longitude, total_fare, status)
			VALUES ($1, 'SAGA-A', '60000000-0000-0000-0000-000000000006', 'Jakarta', -6, 106, 100, $2::ambulance_request_status_enum)`,
			map[string]string{"SEARCHING_FLEET": "ORDER_NOT_PAYABLE", "NO_FLEET_AVAILABLE": "ORDER_NOT_PAYABLE", "FLEET_ASSIGNED": "error", "EN_ROUTE_PICKUP": "error", "ON_SCENE": "error", "EN_ROUTE_HOSPITAL": "error", "ARRIVED_HOSPITAL": "COMPLETED", "COMPLETED": "COMPLETED", "CANCELLED": "ORDER_NOT_PAYABLE", "REQUIRES_REFUND": "REQUIRES_REFUND", "REFUNDED": "REFUNDED"}},
	}
	for _, tc := range cases {
		var statuses []string
		if err := env.PGPool.QueryRow(t.Context(), `SELECT enum_range(NULL::`+tc.store.enum+`)::text[]`).Scan(&statuses); err != nil {
			t.Fatal(err)
		}
		for _, status := range statuses {
			t.Run(tc.store.source+"/"+status, func(t *testing.T) {
				want, ok := tc.want[status]
				if !ok {
					t.Fatalf("enum %s has no settlement rule", status)
				}
				for _, amount := range []int64{100, 101} {
					assertSettlement(t, env, tc.store, tc.insert, status, want, amount)
				}
			})
		}
	}
}

func assertSettlement(t *testing.T, env *testutil.TestEnv, store Store, insert, initial, want string, amount int64) {
	t.Helper()
	ctx := t.Context()
	tx, err := env.PGPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	id := uuid.New()
	if _, err := tx.Exec(ctx, insert, id, initial); err != nil {
		t.Fatal(err)
	}
	if initial == "REQUIRES_REFUND" {
		if _, err := tx.Exec(ctx, `UPDATE `+store.table+` SET refund_reason = 'ORDER_CANCELLED' WHERE id = $1`, id); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Now().UTC().Truncate(time.Second)
	body, err := json.Marshal(Settlement{Target: Target{OrderID: "ORDER-test", Type: store.kind, Ref: id}, Amount: decimal.NewFromInt(amount), At: at})
	if err != nil {
		t.Fatal(err)
	}
	event := events.Event{AggregateID: "ORDER-test", Name: Settled, Data: body}
	handle := store.Subscription(nil).Handler
	wantError := want == "error"
	err = handle(ctx, tx, event)
	if (err != nil) != wantError {
		t.Fatalf("amount %d, want %s: %v", amount, want, err)
	}
	var reason string
	switch {
	case wantError:
		want = initial
		at = time.Time{}
	case amount != 100:
		want, reason = "REQUIRES_REFUND", "AMOUNT_MISMATCH"
	case want == "ORDER_NOT_PAYABLE":
		want, reason = "REQUIRES_REFUND", "ORDER_NOT_PAYABLE"
	case initial == "REQUIRES_REFUND":
		reason = "ORDER_CANCELLED"
	}
	o, err := store.Read(ctx, tx, id)
	if err != nil || o.Status != want || !paidEquals(o.PaidAt, at) || valueOrEmpty(o.RefundReason) != reason {
		t.Fatalf("amount %d, want status=%s paid_at=%s reason=%q, got %+v: %v", amount, want, at, reason, o, err)
	}
	if wantError {
		return
	}
	assertSnapshot := func(wantSnapshot bool) int {
		var payload []byte
		var count int
		if err := tx.QueryRow(ctx, `SELECT payload, count(*) OVER () FROM outbox WHERE source = $1 AND aggregate_id = $2 AND name = $3 ORDER BY seq DESC LIMIT 1`, store.source, id.String(), OrderChanged).Scan(&payload, &count); err != nil {
			t.Fatal(err)
		}
		var order Order
		if err := json.Unmarshal(payload, &order); err != nil {
			t.Fatal(err)
		}
		if order.SnapshotOnly != wantSnapshot {
			t.Fatalf("amount %d, want snapshot_only=%t, got %t", amount, wantSnapshot, order.SnapshotOnly)
		}
		return count
	}
	count := assertSnapshot(o.Status == initial)
	if err := handle(ctx, tx, event); err != nil {
		t.Fatal(err)
	}
	if got := assertSnapshot(true); got != count+1 {
		t.Fatalf("want %d order_changed events after replay, got %d", count+1, got)
	}
	replayed, err := store.Read(ctx, tx, id)
	if err != nil || replayed.Status != o.Status {
		t.Fatalf("want status %s after replay, got %s: %v", o.Status, replayed.Status, err)
	}
}

func paidEquals(got *time.Time, want time.Time) bool {
	if got == nil {
		return want.IsZero()
	}
	return got.Equal(want)
}

func valueOrEmpty(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
