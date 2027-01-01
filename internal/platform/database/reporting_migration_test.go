package database_test

import (
	"errors"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"os"
	"testing"

	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/testutil"
)

func TestReportingMigrationPreservesLegacyRows(t *testing.T) {
	env := testutil.SetupIsolatedTestEnv(t)
	ctx := t.Context()
	dir := testutil.MigrationsDir()
	if err := database.SeedAll(ctx, env.PGPool); err != nil {
		t.Fatal(err)
	}
	if err := database.RollbackMigration(ctx, env.PGPool, dir, countMigrationFiles(t)-13); err != nil {
		t.Fatal(err)
	}
	if _, err := env.PGPool.Exec(ctx, `INSERT INTO audit_logs (actor_name,user_role,action,description,entity_type,entity_id) VALUES ('legacy','SYSTEM','LEGACY','legacy audit','SYSTEM','old');
 INSERT INTO ambulance_requests (request_code,patient_id,pickup_address,pickup_latitude,pickup_longitude,status,total_fare,billing_status) VALUES ('LEGACY-AUDITED','60000000-0000-0000-0000-000000000006','Jakarta',-6.2,106.8,'ARRIVED_HOSPITAL',50,'ISSUED');
 INSERT INTO audit_logs (actor_name,user_role,action,description,entity_type,entity_id) VALUES ('legacy','SYSTEM','AMBULANCE_BILLED','legacy billing','PAYMENT','ORDER-LEGACY-AUDITED');
 INSERT INTO financial_ledger_entries (order_id,entry_type,amount,balance_after,reason_code) VALUES ('legacy','CREDIT',50,50,'LEGACY');
 INSERT INTO consultations (consultation_code,patient_id,doctor_id,price,status) VALUES ('TC-LEGACY','60000000-0000-0000-0000-000000000006','21000000-0000-0000-0000-000000000002',50,'ACTIVE')`); err != nil {
		t.Fatal(err)
	}
	if err := database.RunMigrations(ctx, env.PGPool, os.DirFS(dir)); err != nil {
		t.Fatal(err)
	}
	var good bool
	if err := env.PGPool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM audit_logs WHERE action='LEGACY' AND event_id IS NULL AND description='legacy audit')
 AND EXISTS(SELECT 1 FROM reporting_ledger WHERE singleton AND balance_after=50)
 AND EXISTS(SELECT 1 FROM reporting_orders WHERE order_type='CONSULTATION' AND status='ACTIVE')
 AND EXISTS(SELECT 1 FROM notification_orders WHERE order_code='TC-LEGACY')
 AND NOT EXISTS(SELECT 1 FROM notification_deliveries)
 AND EXISTS(SELECT 1 FROM ambulance_requests WHERE request_code='LEGACY-AUDITED' AND billing_audited)
 AND to_regclass('idx_reporting_orders_type_status') IS NOT NULL
 AND (SELECT count(*) FROM reporting_fleets)=(SELECT count(*) FROM ambulance_fleets)
 AND (SELECT count(*) FROM reporting_providers)=(SELECT count(*) FROM healthcare_providers)
 AND (SELECT count(*) FROM notification_users)=(SELECT count(*) FROM users)`).Scan(&good); err != nil || !good {
		t.Fatalf("legacy baseline incomplete: %v", err)
	}
}

func TestFleetTriggerSharesEventAggregateLock(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	ctx := t.Context()
	if err := database.SeedAll(ctx, env.PGPool); err != nil {
		t.Fatal(err)
	}
	const fleet = "41000000-0000-0000-0000-000000000004"
	lock, err := env.PGPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Rollback(ctx) }()
	if _, err := lock.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "ambulance:"+fleet); err != nil {
		t.Fatal(err)
	}
	const stmt = `UPDATE ambulance_fleets SET operational_status='MAINTENANCE' WHERE id=$1`
	err = pgx.BeginFunc(ctx, env.PGPool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout='100ms'`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, stmt, fleet)
		return err
	})
	var conflict *pgconn.PgError
	if !errors.As(err, &conflict) || conflict.Code != "55P03" {
		t.Fatalf("fleet trigger did not wait for event lock: %v", err)
	}
	if err := lock.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := env.PGPool.Exec(ctx, stmt, fleet); err != nil {
		t.Fatal(err)
	}
	var present bool
	if err := env.PGPool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM outbox WHERE source='ambulance' AND name='fleet_changed' AND aggregate_id=$1 AND payload->>'operational_status'='MAINTENANCE' AND trace_context='{}'::jsonb)`, fleet).Scan(&present); err != nil || !present {
		t.Fatalf("missing fleet outbox row: %v", err)
	}
}
