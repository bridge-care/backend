package ambulance_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bridge-care/backend/internal/domain/ambulance"
	"github.com/bridge-care/backend/internal/platform/authz"
	"github.com/bridge-care/backend/internal/testutil"
)

func TestArrivalsWaitingForContactLeavePoolAvailable(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	pool, lookups := arrivalPool(t, env)
	repo := ambulance.NewRepository(pool)
	results := make(chan error, 4)
	for i := range cap(results) {
		id := insertArrivalRequest(t, env, i)
		go func() { results <- attemptArrival(t.Context(), repo, id) }()
	}
	waitForArrivalLookups(t, lookups, 2)
	publishArrivalContacts(t, pool)
	for range cap(results) {
		if err := <-results; err != nil {
			t.Errorf("expected arrival to succeed once contact was copied: %v", err)
		}
	}
}

func TestArrivalRechecksTransitionAfterContactWait(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	pool, lookups := arrivalPool(t, env)
	id := insertArrivalRequest(t, env, 0)
	result := make(chan error, 1)
	go func() { result <- attemptArrival(t.Context(), ambulance.NewRepository(pool), id) }()
	waitForArrivalLookups(t, lookups, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 750*time.Millisecond)
	defer cancel()
	if _, err := env.PGPool.Exec(ctx, `UPDATE ambulance_requests SET status = 'ARRIVED_HOSPITAL' WHERE id = $1`, id); err != nil {
		t.Fatalf("changing status during contact wait should not block: %v", err)
	}
	publishArrivalContacts(t, pool)
	if err := <-result; !errors.Is(err, ambulance.ErrInvalidTransition) {
		t.Fatalf("expected recheck to reject arrival, got %v", err)
	}
}

func attemptArrival(ctx context.Context, repo *ambulance.Repository, id uuid.UUID) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err := repo.TransitionStatusTx(ctx, id, authz.Subject{UserID: uuid.New(), Role: "DISPATCHER"}, "ARRIVED_HOSPITAL")
	return err
}

func insertArrivalRequest(t *testing.T, env *testutil.TestEnv, n int) uuid.UUID {
	t.Helper()
	patient, id := uuid.New(), uuid.New()
	if _, err := env.PGPool.Exec(t.Context(), `
		INSERT INTO users (id, email, password_hash, full_name, phone_number, role)
		VALUES ($1, $2, 'xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx', 'Patient', $3, 'PATIENT')
	`, patient, fmt.Sprintf("arrival-%d@example.net", n), fmt.Sprintf("081100000%02d", n)); err != nil {
		t.Fatal(err)
	}
	if _, err := env.PGPool.Exec(t.Context(), `
		INSERT INTO ambulance_requests (id, request_code, patient_id, pickup_address, pickup_latitude, pickup_longitude, status)
		VALUES ($1, $3, $2, 'Jakarta', -6.19, 106.84, 'EN_ROUTE_HOSPITAL')
	`, id, patient, fmt.Sprintf("arrival-%d", n)); err != nil {
		t.Fatal(err)
	}
	return id
}

func publishArrivalContacts(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 750*time.Millisecond)
	defer cancel()
	if _, err := pool.Exec(ctx, `
		INSERT INTO ambulance_users (id, role, is_active, full_name, email, phone_number, version)
		SELECT id, role, is_active, full_name, email, phone_number, 1 FROM users
	`); err != nil {
		t.Fatalf("copy writer could not get a pool connection while arrivals waited: %v", err)
	}
}

func arrivalPool(t *testing.T, env *testutil.TestEnv) (*pgxpool.Pool, <-chan uuid.UUID) {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(env.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	lookups := make(contactQueryTracer, 32)
	cfg.ConnConfig.Tracer = lookups
	cfg.MaxConns = 2
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool, lookups
}

func waitForArrivalLookups(t *testing.T, lookups <-chan uuid.UUID, count int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	seen := make(map[uuid.UUID]bool)
	for len(seen) < count {
		select {
		case patient := <-lookups:
			seen[patient] = true
		case <-ctx.Done():
			t.Fatalf("only %d distinct contacts polled, want %d", len(seen), count)
		}
	}
}

type contactQueryTracer chan uuid.UUID

func (tracer contactQueryTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.Contains(data.SQL, "FROM ambulance_users WHERE id") && len(data.Args) == 1 {
		if id, ok := data.Args[0].(uuid.UUID); ok {
			select {
			case tracer <- id:
			default:
			}
		}
	}
	return ctx
}

func (contactQueryTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}
