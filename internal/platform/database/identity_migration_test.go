package database_test

import (
	"context"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/platform/events"
	"github.com/bridge-care/backend/internal/platform/identitycopy"
	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/internal/testutil/identitytest"
)

func TestIdentityCopyMigrationRebuildsFromLegacyRows(t *testing.T) {
	env := testutil.SetupIsolatedTestEnv(t)
	ctx := t.Context()
	if err := database.SeedAll(ctx, env.PGPool); err != nil {
		t.Fatal(err)
	}
	dir := testutil.MigrationsDir()
	if err := database.RollbackMigration(ctx, env.PGPool, dir, countMigrationFiles(t)-11); err != nil {
		t.Fatal(err)
	}
	var dropped bool
	if err := env.PGPool.QueryRow(ctx, `SELECT to_regclass('booking_users') IS NULL`).Scan(&dropped); err != nil || !dropped {
		t.Fatalf("identity copies were not dropped: %v", err)
	}
	if _, err := env.PGPool.Exec(ctx, `
        TRUNCATE outbox RESTART IDENTITY;
		INSERT INTO uploaded_files (id, uploader_id, stored_filename, mime_type, size_bytes)
		VALUES ('f0000000-0000-0000-0000-000000000001', '60000000-0000-0000-0000-000000000006', 'legacy.pdf', 'application/pdf', 12)
	`); err != nil {
		t.Fatal(err)
	}
	if err := database.RunMigrations(ctx, env.PGPool, os.DirFS(dir)); err != nil {
		t.Fatal(err)
	}
	var complete bool
	if err := env.PGPool.QueryRow(ctx, `
		SELECT (SELECT count(*) FROM users) = (SELECT count(*) FROM booking_users WHERE version = 0)
		   AND (SELECT count(*) FROM users) = (SELECT count(*) FROM consultation_users WHERE version = 0)
		   AND (SELECT count(*) FROM users) = (SELECT count(*) FROM ambulance_users WHERE version = 0)
		   AND (SELECT count(*) FROM healthcare_providers) = (SELECT count(*) FROM booking_providers WHERE version = 0)
		   AND (SELECT count(*) FROM healthcare_providers) = (SELECT count(*) FROM consultation_providers WHERE version = 0)
		   AND EXISTS (SELECT 1 FROM consultation_files WHERE id = 'f0000000-0000-0000-0000-000000000001' AND version = 0)
	`).Scan(&complete); err != nil || !complete {
		t.Fatalf("missing version-0 rows after reapplying identity migration: %v", err)
	}
}

func TestIdentityCopyMigrationRejectsStaleEvents(t *testing.T) {
	env := testutil.SetupIsolatedTestEnv(t)
	ctx := t.Context()
	if err := database.SeedAll(ctx, env.PGPool); err != nil {
		t.Fatal(err)
	}
	patient := uuid.MustParse("60000000-0000-0000-0000-000000000006")
	if err := pgx.BeginFunc(ctx, env.PGPool, func(tx pgx.Tx) error { return identitycopy.AppendUser(ctx, tx, patient) }); err != nil {
		t.Fatal(err)
	}
	provider := uuid.MustParse("21000000-0000-0000-0000-000000000002")
	pruned := capturePrunedProviderEvent(t, env, provider)
	dir := testutil.MigrationsDir()
	if err := database.RollbackMigration(ctx, env.PGPool, dir, countMigrationFiles(t)-11); err != nil {
		t.Fatal(err)
	}
	if _, err := env.PGPool.Exec(ctx, `UPDATE users SET full_name = 'Legacy change' WHERE id = $1`, patient); err != nil {
		t.Fatal(err)
	}
	if _, err := env.PGPool.Exec(ctx, `UPDATE healthcare_providers SET is_verified = false WHERE id = $1`, provider); err != nil {
		t.Fatal(err)
	}
	if err := database.RunMigrations(ctx, env.PGPool, os.DirFS(dir)); err != nil {
		t.Fatal(err)
	}
	assertPrunedProviderEventIgnored(t, env, provider, pruned)
	identitytest.StartRelay(t, env)
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		var processed bool
		err := env.PGPool.QueryRow(ctx, `SELECT published_at IS NOT NULL FROM outbox WHERE source = 'identity' AND aggregate_id = $1`, patient.String()).Scan(&processed)
		return processed, err
	})
	assertMigratedPatientName(t, env, patient, "Legacy change")
	if _, err := env.PGPool.Exec(ctx, `DELETE FROM outbox WHERE source = 'identity'`); err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, env.PGPool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE users SET full_name = 'New event' WHERE id = $1`, patient); err != nil {
			return err
		}
		return identitycopy.AppendUser(ctx, tx, patient)
	}); err != nil {
		t.Fatal(err)
	}
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		return patientCopiesMatch(ctx, env, patient, "New event")
	})
}

func capturePrunedProviderEvent(t *testing.T, env *testutil.TestEnv, provider uuid.UUID) events.Event {
	t.Helper()
	ctx := t.Context()
	if err := pgx.BeginFunc(ctx, env.PGPool, func(tx pgx.Tx) error { return identitycopy.AppendProvider(ctx, tx, provider) }); err != nil {
		t.Fatal(err)
	}
	var event events.Event
	if err := env.PGPool.QueryRow(ctx, `
		DELETE FROM outbox WHERE source = 'identity' AND name = 'provider_changed' AND aggregate_id = $1
		RETURNING id, seq, source, name, aggregate_id, occurred_at, payload
	`, provider.String()).Scan(&event.ID, &event.Version, &event.Source, &event.Name, &event.AggregateID, &event.OccurredAt, &event.Data); err != nil {
		t.Fatal(err)
	}
	return event
}

func assertPrunedProviderEventIgnored(t *testing.T, env *testutil.TestEnv, provider uuid.UUID, event events.Event) {
	t.Helper()
	processor := events.NewProcessor(env.PGPool)
	for _, sub := range identitycopy.Subscriptions()[:2] {
		if err := processor.Process(t.Context(), sub, event, 1); err != nil {
			t.Fatal(err)
		}
	}
	var stillUnverified bool
	if err := env.PGPool.QueryRow(t.Context(), `
		SELECT NOT b.is_verified AND NOT c.is_verified FROM booking_providers b JOIN consultation_providers c USING (id) WHERE b.id = $1
	`, provider).Scan(&stillUnverified); err != nil || !stillUnverified {
		t.Fatalf("event pruned from outbox replaced provider copies: %v", err)
	}
}

func assertMigratedPatientName(t *testing.T, env *testutil.TestEnv, patient uuid.UUID, want string) {
	t.Helper()
	if same, err := patientCopiesMatch(t.Context(), env, patient, want); err != nil || !same {
		t.Fatalf("identity copies do not match %q: %v", want, err)
	}
}

func patientCopiesMatch(ctx context.Context, env *testutil.TestEnv, patient uuid.UUID, want string) (bool, error) {
	var same bool
	err := env.PGPool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM users u JOIN booking_users b USING (id) JOIN consultation_users c USING (id) JOIN ambulance_users a USING (id)
			WHERE u.id = $1 AND u.full_name = $2 AND u.full_name = b.full_name AND u.full_name = c.full_name AND u.full_name = a.full_name
		)
	`, patient, want).Scan(&same)
	return same, err
}
