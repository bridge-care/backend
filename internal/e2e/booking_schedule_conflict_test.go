package e2e_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/bridge-care/backend/internal/testutil"
)

func verifyBookingScheduleConflict(t *testing.T, f bookingServiceFixture) {
	t.Helper()
	pool := f.owner.PGPool
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	provider := uuid.New()
	first, second := uuid.New(), uuid.New()
	for _, id := range []uuid.UUID{first, second} {
		if _, err := pool.Exec(ctx, `INSERT INTO home_care_bookings (id,booking_code,patient_id,healthcare_provider_id,
		 booking_period,service_address,service_latitude,service_longitude,base_price,total_price,status)
		 VALUES ($1,$2,$3,$4,tstzrange(date_trunc('day',now()),date_trunc('day',now())+interval '1 hour','[)'),'Jakarta',-6,106,100,100,'PENDING_PAYMENT')`,
			id, "HC-RACE-"+id.String()[:8], uuid.New(), provider); err != nil {
			t.Fatal(err)
		}
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	const confirm = `UPDATE home_care_bookings SET status='CONFIRMED' WHERE id=$1`
	if _, err := tx.Exec(ctx, confirm, first); err != nil {
		t.Fatal(err)
	}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var pid int32
	if err := conn.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		conn.Release()
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		defer conn.Release()
		_, err := conn.Exec(ctx, confirm, second)
		result <- err
	}()
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		var blocked bool
		err := pool.QueryRow(ctx, `SELECT cardinality(pg_blocking_pids($1)) > 0`, pid).Scan(&blocked)
		return blocked, err
	})
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	var pgErr *pgconn.PgError
	if err := <-result; !errors.As(err, &pgErr) || pgErr.Code != "23P01" || pgErr.ConstraintName != "exclude_provider_overlapping_confirmed_bookings" {
		t.Fatalf("second confirmation should hit the exclusion constraint: %v", err)
	}
	var confirmed int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM home_care_bookings WHERE healthcare_provider_id=$1 AND status='CONFIRMED'`, provider).Scan(&confirmed); err != nil || confirmed != 1 {
		t.Fatalf("expected one confirmed booking, got %d: %v", confirmed, err)
	}
}
