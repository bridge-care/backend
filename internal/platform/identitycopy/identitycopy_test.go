package identitycopy_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/domain/auth"
	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/platform/events"
	"github.com/bridge-care/backend/internal/platform/identitycopy"
	"github.com/bridge-care/backend/internal/platform/storage"
	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/internal/testutil/identitytest"
)

var seededPatient = uuid.MustParse("60000000-0000-0000-0000-000000000006")

func TestIdentityVersionNeverGoesBack(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	processor := events.NewProcessor(env.PGPool)
	sub := identitycopy.Subscriptions()[0]
	for _, version := range []int64{2, 1} {
		event := events.Event{ID: uuid.New(), Source: "identity", Name: "user_changed", AggregateID: seededPatient.String(), Version: version}
		name := "old"
		if version == 2 {
			name = "new"
		}
		data, err := json.Marshal(map[string]any{
			"id": seededPatient, "full_name": name, "role": "PATIENT", "is_active": true, "email": "test@example.net", "phone_number": "0812",
		})
		if err != nil {
			t.Fatal(err)
		}
		event.Data = data
		if err := processor.Process(t.Context(), sub, event, 1); err != nil {
			t.Fatal(err)
		}
	}
	var name string
	var version int64
	if err := env.PGPool.QueryRow(t.Context(), `SELECT full_name, version FROM booking_users WHERE id = $1`, seededPatient).Scan(&name, &version); err != nil || name != "new" || version != 2 {
		t.Fatalf("stale event changed projection: %q v%d, %v", name, version, err)
	}
}

func TestConcurrentProfileChangesAndRolledBackEvent(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	ctx := t.Context()
	if err := database.SeedAll(ctx, env.PGPool); err != nil {
		t.Fatal(err)
	}
	identitytest.StartRelay(t, env)
	repo := auth.NewRepository(env.PGPool)
	name, phone := "Nama Pasien Baru", "+6281101010202"
	var wg sync.WaitGroup
	start := make(chan struct{})
	for _, patch := range []*auth.UpdateProfileRequest{{FullName: &name}, {PhoneNumber: &phone}} {
		wg.Go(func() {
			<-start
			if _, err := repo.UpdateProfileTx(ctx, seededPatient, "PATIENT", nil, nil, nil, nil, patch); err != nil {
				t.Error(err)
			}
		})
	}
	close(start)
	wg.Wait()
	assertCurrentProfileProjection(t, env, name, phone)

	tx, err := env.PGPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `UPDATE users SET full_name = 'Uncommitted' WHERE id = $1`, seededPatient); err != nil {
		t.Fatal(err)
	}
	if err := identitycopy.AppendUser(ctx, tx, seededPatient); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := env.PGPool.QueryRow(ctx, `SELECT count(*) FROM outbox WHERE aggregate_id = $1`, seededPatient.String()).Scan(&count); err != nil || count != 2 {
		t.Fatalf("expected exactly two committed events, got %d: %v", count, err)
	}
}

func assertCurrentProfileProjection(t *testing.T, env *testutil.TestEnv, name, phone string) {
	t.Helper()
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		var ready bool
		err := env.PGPool.QueryRow(ctx, `
			SELECT COUNT(*) = 3 FROM (
				SELECT id, version, full_name, phone_number FROM booking_users
				UNION ALL SELECT id, version, full_name, phone_number FROM consultation_users
				UNION ALL SELECT id, version, full_name, phone_number FROM ambulance_users
			) c JOIN users u ON u.id = c.id
			WHERE c.id = $1 AND c.full_name = u.full_name AND c.phone_number = u.phone_number
			  AND c.full_name = $2 AND c.phone_number = $3
			  AND c.version = (SELECT max(seq) FROM outbox WHERE aggregate_id = $1::uuid::text)
		`, seededPatient, name, phone).Scan(&ready)
		return ready, err
	})
}

func TestRepublishRestoresCopiesWithOnlyAllowedPayload(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	ctx := t.Context()
	if err := database.SeedAll(ctx, env.PGPool); err != nil {
		t.Fatal(err)
	}
	fileID := uuid.New()
	if err := storage.NewRepository(env.PGPool).InsertFile(ctx, &storage.FileMetadata{
		ID: fileID, UploaderID: seededPatient, StoredFilename: "identity.pdf", MIMEType: "application/pdf", SizeBytes: 10, Purpose: "CONSULTATION_ATTACHMENT", CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.PGPool.Exec(ctx, `UPDATE outbox SET published_at = now() WHERE name = 'file_uploaded'`); err != nil {
		t.Fatal(err)
	}
	if _, err := env.PGPool.Exec(ctx, `TRUNCATE booking_users, booking_providers, consultation_users, consultation_providers, consultation_files, ambulance_users`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := identitycopy.Republish(ctx, env.PGPool, "users,providers,files"); err != nil {
			t.Fatal(err)
		}
	}
	assertSnapshotFields(t, env)
	identitytest.StartRelay(t, env)
	doctor := uuid.MustParse("20000000-0000-0000-0000-000000000002")
	provider := uuid.MustParse("21000000-0000-0000-0000-000000000002")
	testutil.WaitRegisteredIdentity(t, env, doctor, &provider)
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		var ready bool
		err := env.PGPool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM consultation_files WHERE id = $1 AND uploader_id = $2 AND version > 0)`, fileID, seededPatient).Scan(&ready)
		return ready, err
	})
}

func assertSnapshotFields(t *testing.T, env *testutil.TestEnv) {
	t.Helper()
	rows, err := env.PGPool.Query(t.Context(), `SELECT DISTINCT name, key FROM outbox CROSS JOIN LATERAL jsonb_object_keys(payload) AS key WHERE source = 'identity'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	allowed := map[string]map[string]bool{
		"user_changed":     {"id": true, "role": true, "is_active": true, "full_name": true, "email": true, "phone_number": true},
		"provider_changed": {"id": true, "user_id": true, "is_verified": true, "specialization": true, "str_number": true, "hourly_rate": true, "bio": true, "rating": true, "total_reviews": true, "verification_status": true},
		"file_uploaded":    {"id": true, "uploader_id": true},
	}
	seen := make(map[string]int)
	for rows.Next() {
		var name, field string
		if err := rows.Scan(&name, &field); err != nil {
			t.Fatal(err)
		}
		if !allowed[name][field] {
			t.Errorf("forbidden snapshot field: %s.%s", name, field)
		}
		seen[name]++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for name, fields := range allowed {
		if seen[name] != len(fields) {
			t.Errorf("incomplete snapshot %s: %d fields", name, seen[name])
		}
	}
}
