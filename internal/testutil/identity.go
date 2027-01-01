package testutil

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/database"
)

func CopyIdentityFixtures(t testing.TB, env *TestEnv) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tx, err := env.PGPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := database.CopyIdentityBaseline(ctx, tx); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
}

func WaitIdentity(t *testing.T, predicate func(context.Context) (bool, error)) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		ok, err := predicate(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("identity projection did not reach the expected state")
		case <-ticker.C:
		}
	}
}

func WaitRegisteredIdentity(t *testing.T, env *TestEnv, userID uuid.UUID, providerID *uuid.UUID) {
	t.Helper()
	WaitIdentity(t, func(ctx context.Context) (bool, error) {
		var ready bool
		err := env.PGPool.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM booking_users WHERE id = $1 AND version > 0)
			   AND EXISTS (SELECT 1 FROM consultation_users WHERE id = $1 AND version > 0)
			   AND EXISTS (SELECT 1 FROM ambulance_users WHERE id = $1 AND version > 0)
			   AND ($2::uuid IS NULL OR (
			       EXISTS (SELECT 1 FROM booking_providers WHERE id = $2 AND version > 0)
			   AND EXISTS (SELECT 1 FROM consultation_providers WHERE id = $2 AND version > 0)))
		`, userID, providerID).Scan(&ready)
		return ready, err
	})
}
