package architecture

import (
	"os"
	"strings"
	"testing"

	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/bridge-care/backend/internal/testutil"
)

var tableOwners = map[string]string{
	"identity":     "users user_profiles healthcare_providers uploaded_files identity_attachment_grants",
	"booking":      "service_catalogs provider_services home_care_bookings home_care_action_summaries booking_users booking_providers",
	"consultation": "consultations consultation_messages doctor_schedules consultation_users consultation_providers consultation_files",
	"ambulance":    "ambulance_fleets ambulance_requests ambulance_telemetry_locations ambulance_coverage_areas ambulance_users",
	"payment":      "payments payment_webhook_events financial_ledger_entries ledger_opening_balance payment_orders",
	"notification": "device_tokens notification_logs notification_users notification_orders notification_deliveries notification_push_receipts",
	"reporting":    "audit_logs reporting_orders reporting_providers reporting_fleets reporting_ledger",
	"shared":       "outbox inbox dead_events schema_migrations",
}

func ownersByTable(t *testing.T) map[string]string {
	t.Helper()
	owners := map[string]string{}
	for owner, tables := range tableOwners {
		for _, table := range strings.Fields(tables) {
			if prior := owners[table]; prior != "" {
				t.Fatalf("table %s has two owners: %s and %s", table, prior, owner)
			}
			owners[table] = owner
		}
	}
	return owners
}

func TestSchemaHasOwnersAndNoCrossDomainForeignKeys(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	ctx := t.Context()
	owners := ownersByTable(t)
	rows, err := env.PGPool.Query(ctx, `SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
 WHERE n.nspname='public' AND c.relkind IN ('r','p')
 AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid='pg_class'::regclass AND d.objid=c.oid AND d.refclassid='pg_extension'::regclass AND d.deptype='e')`)
	if err != nil {
		t.Fatal(err)
	}
	tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, table := range tables {
		if owners[table] == "" {
			t.Errorf("table %s has no owner", table)
		}
		seen[table] = true
	}
	for table := range owners {
		if !seen[table] {
			t.Errorf("owned table %s is missing", table)
		}
	}
	rows, err = env.PGPool.Query(ctx, `SELECT fk.conname, origin.relname, target.relname
 FROM pg_constraint fk JOIN pg_class origin ON origin.oid=fk.conrelid
 JOIN pg_class target ON target.oid=fk.confrelid JOIN pg_namespace n ON n.oid=origin.relnamespace
 WHERE fk.contype='f' AND n.nspname='public' ORDER BY fk.conname`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var name, origin, target string
		if err := rows.Scan(&name, &origin, &target); err != nil {
			t.Fatal(err)
		}
		if owners[origin] != owners[target] || owners[origin] == "" {
			t.Errorf("cross-domain FK %s: %s -> %s", name, origin, target)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}

func TestOwnershipMigrationRoundTripPreservesLegacyAndOrphanRows(t *testing.T) {
	env := testutil.SetupIsolatedTestEnv(t)
	ctx := t.Context()
	dir := testutil.MigrationsDir()
	if err := database.RollbackMigration(ctx, env.PGPool, dir, 2); err != nil {
		t.Fatal(err)
	}
	if err := database.SeedAll(ctx, env.PGPool); err != nil {
		t.Fatal(err)
	}
	patient := uuid.MustParse("60000000-0000-0000-0000-000000000006")
	orphan := uuid.New()
	insert := func(user uuid.UUID, token string) error {
		_, err := env.PGPool.Exec(ctx, `INSERT INTO device_tokens (user_id,fcm_token) VALUES ($1,$2)`, user, token)
		return err
	}
	if err := insert(patient, "legacy"); err != nil {
		t.Fatal(err)
	}
	if err := database.RunMigrations(ctx, env.PGPool, os.DirFS(dir)); err != nil {
		t.Fatal(err)
	}
	if err := insert(orphan, "orphan"); err != nil {
		t.Fatal(err)
	}
	if err := database.RollbackMigration(ctx, env.PGPool, dir, 2); err != nil {
		t.Fatal(err)
	}
	var restored int
	if err := env.PGPool.QueryRow(ctx, `SELECT count(*) FROM pg_constraint WHERE contype='f' AND NOT convalidated`).Scan(&restored); err != nil || restored != 16 {
		t.Fatalf("restored NOT VALID=%d: %v", restored, err)
	}
	if err := insert(orphan, "blocked"); database.ErrorCode(err) != "23503" {
		t.Fatalf("restored FK did not reject orphan: %v", err)
	}
	if err := database.RunMigrations(ctx, env.PGPool, os.DirFS(dir)); err != nil {
		t.Fatal(err)
	}
	var preserved int
	if err := env.PGPool.QueryRow(ctx, `SELECT count(*) FROM device_tokens WHERE (user_id=$1 AND fcm_token='legacy') OR (user_id=$2 AND fcm_token='orphan')`, patient, orphan).Scan(&preserved); err != nil || preserved != 2 {
		t.Fatalf("preserved=%d: %v", preserved, err)
	}
	if err := insert(orphan, "unblocked"); err != nil {
		t.Fatal(err)
	}
}
