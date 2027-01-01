package sagatest

import (
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func CheckAmbulanceOrderRepublish(t *testing.T, pool *pgxpool.Pool, republish func()) {
	t.Helper()
	ctx := t.Context()
	id := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO ambulance_requests (id, request_code, patient_id, pickup_address, pickup_latitude, pickup_longitude)
		VALUES ($1, $2, $3, 'Jakarta', -6.2, 106.8)`, id, "REPLAY-"+id.String()[:8], uuid.New()); err != nil {
		t.Fatal(err)
	}
	republish()

	var events, snapshots int
	if err := pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE payload->'snapshot_only' = 'true'::jsonb)
		FROM outbox WHERE source='ambulance' AND name='order_changed' AND aggregate_id=$1`, id.String()).Scan(&events, &snapshots); err != nil {
		t.Fatal(err)
	}
	if events != 1 || snapshots != 1 {
		t.Fatalf("order %s: expected one order_changed with snapshot_only=true, got %d events and %d snapshots", id, events, snapshots)
	}
}
