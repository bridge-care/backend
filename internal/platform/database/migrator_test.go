package database_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/testutil"
)

func TestRunMigrationsIdempotentAndTracked(t *testing.T) {
	env := testutil.SetupIsolatedTestEnv(t)
	ctx := context.Background()

	var trackedCount int
	err := env.PGPool.QueryRow(ctx, "SELECT COUNT(*) FROM schema_migrations").Scan(&trackedCount)
	if err != nil || trackedCount != countMigrationFiles(t) {
		t.Fatalf("expected %d tracked migrations, got %d err=%v", countMigrationFiles(t), trackedCount, err)
	}

	if err := database.RunMigrations(ctx, env.PGPool, os.DirFS(testutil.MigrationsDir())); err != nil {
		t.Fatalf("second RunMigrations call failed: %v", err)
	}

	assert000009TablesAndColumns(ctx, t, env)
	assert000009Indexes(ctx, t, env)
	assert000009Enums(ctx, t, env)
}

func countMigrationFiles(t *testing.T) int {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(testutil.MigrationsDir(), "*.up.sql"))
	if err != nil {
		t.Fatalf("list migration files error: %v", err)
	}
	return len(files)
}

func TestRollbackAndReapplyMigrations(t *testing.T) {
	env := testutil.SetupIsolatedTestEnv(t)
	ctx := context.Background()

	if err := database.RollbackMigration(ctx, env.PGPool, testutil.MigrationsDir(), 0); err == nil {
		t.Fatalf("expected error for non-positive rollback steps")
	}

	if err := database.RollbackMigration(ctx, env.PGPool, testutil.MigrationsDir(), countMigrationFiles(t)-7); err != nil {
		t.Fatalf("rollback to version 7 failed: %v", err)
	}

	var trackedCount int
	if err := env.PGPool.QueryRow(ctx, "SELECT COUNT(*) FROM schema_migrations").Scan(&trackedCount); err != nil {
		t.Fatalf("query schema_migrations after rollback error: %v", err)
	}
	if trackedCount != 7 {
		t.Fatalf("expected 7 tracked migrations after rollback, got %d", trackedCount)
	}

	var uploadedFilesExists bool
	err := env.PGPool.QueryRow(
		ctx,
		"SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema = 'public' AND table_name = 'uploaded_files')",
	).Scan(&uploadedFilesExists)
	if err != nil || uploadedFilesExists {
		t.Fatalf("expected uploaded_files dropped, exists=%v err=%v", uploadedFilesExists, err)
	}

	var summaryExists bool
	err = env.PGPool.QueryRow(
		ctx,
		"SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema = 'public' AND table_name = 'home_care_action_summaries')",
	).Scan(&summaryExists)
	if err != nil || summaryExists {
		t.Fatalf("expected home_care_action_summaries dropped, exists=%v err=%v", summaryExists, err)
	}

	var emailMaxLen int
	err = env.PGPool.QueryRow(
		ctx,
		"SELECT character_maximum_length FROM information_schema.columns WHERE table_name = 'users' AND column_name = 'email'",
	).Scan(&emailMaxLen)
	if err != nil || emailMaxLen != 255 {
		t.Fatalf("expected users.email reverted to 255, got %d err=%v", emailMaxLen, err)
	}

	if err := database.RunMigrations(ctx, env.PGPool, os.DirFS(testutil.MigrationsDir())); err != nil {
		t.Fatalf("re-apply RunMigrations failed: %v", err)
	}
	if err := database.RunMigrations(ctx, env.PGPool, os.DirFS("non-existent-dir")); err == nil {
		t.Fatalf("expected error on missing migrations directory")
	}
}

func TestSeedAllIdempotentAndComplete(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	ctx := context.Background()

	if err := database.SeedAll(ctx, env.PGPool); err != nil {
		t.Fatalf("first SeedAll failed: %v", err)
	}
	if err := database.SeedAll(ctx, env.PGPool); err != nil {
		t.Fatalf("second SeedAll must be idempotent, got: %v", err)
	}

	var distinctRoles int
	err := env.PGPool.QueryRow(ctx, "SELECT COUNT(DISTINCT role) FROM users").Scan(&distinctRoles)
	if err != nil || distinctRoles != 7 {
		t.Fatalf("expected 7 distinct seeded user roles, got %d err=%v", distinctRoles, err)
	}

	var unverifiedProviders int
	err = env.PGPool.QueryRow(ctx, "SELECT COUNT(*) FROM healthcare_providers WHERE is_verified = FALSE").Scan(&unverifiedProviders)
	if err != nil || unverifiedProviders < 1 {
		t.Fatalf("expected at least 1 unverified provider seeded, got %d err=%v", unverifiedProviders, err)
	}

	var scheduleCount int
	err = env.PGPool.QueryRow(ctx, "SELECT COUNT(*) FROM doctor_schedules").Scan(&scheduleCount)
	if err != nil || scheduleCount < 1 {
		t.Fatalf("expected seeded doctor_schedules, got %d err=%v", scheduleCount, err)
	}

	var areaCount int
	err = env.PGPool.QueryRow(ctx, "SELECT COUNT(*) FROM ambulance_coverage_areas").Scan(&areaCount)
	if err != nil || areaCount < 1 {
		t.Fatalf("expected seeded ambulance_coverage_areas, got %d err=%v", areaCount, err)
	}
}

func assert000009TablesAndColumns(ctx context.Context, t *testing.T, env *testutil.TestEnv) {
	t.Helper()
	expectedTables := []string{"home_care_action_summaries", "doctor_schedules", "ambulance_coverage_areas"}
	for _, tbl := range expectedTables {
		var exists bool
		err := env.PGPool.QueryRow(
			ctx,
			"SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema = 'public' AND table_name = $1)",
			tbl,
		).Scan(&exists)
		if err != nil || !exists {
			t.Fatalf("expected table %s to exist, exists=%v err=%v", tbl, exists, err)
		}
	}

	expectedCols := []struct {
		table string
		col   string
	}{
		{"user_profiles", "blood_type"},
		{"healthcare_providers", "str_document_url"},
		{"healthcare_providers", "verification_status"},
		{"ambulance_requests", "total_fare"},
	}
	for _, item := range expectedCols {
		var exists bool
		err := env.PGPool.QueryRow(
			ctx,
			"SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_name = $1 AND column_name = $2)",
			item.table, item.col,
		).Scan(&exists)
		if err != nil || !exists {
			t.Fatalf("expected column %s.%s to exist, exists=%v err=%v", item.table, item.col, exists, err)
		}
	}

	var reasonCodeLen int
	err := env.PGPool.QueryRow(
		ctx,
		"SELECT character_maximum_length FROM information_schema.columns WHERE table_name = 'financial_ledger_entries' AND column_name = 'reason_code'",
	).Scan(&reasonCodeLen)
	if err != nil || reasonCodeLen != 50 {
		t.Fatalf("expected reason_code length 50, got %d err=%v", reasonCodeLen, err)
	}
}

func assert000009Indexes(ctx context.Context, t *testing.T, env *testutil.TestEnv) {
	t.Helper()
	expectedIndexes := []string{
		"idx_provider_services_service",
		"idx_consultation_messages_sender",
		"idx_ambulance_requests_patient",
		"idx_ambulance_requests_fleet",
		"idx_payments_booking",
		"idx_payments_consultation",
		"idx_payments_ambulance_request",
		"idx_financial_ledger_payment",
		"idx_action_summaries_booking",
		"idx_action_summaries_provider",
		"idx_doctor_schedules_doctor",
		"idx_ambulance_coverage_boundary",
	}
	for _, idx := range expectedIndexes {
		var exists bool
		err := env.PGPool.QueryRow(
			ctx,
			"SELECT EXISTS (SELECT 1 FROM pg_indexes WHERE schemaname = 'public' AND indexname = $1)",
			idx,
		).Scan(&exists)
		if err != nil || !exists {
			t.Fatalf("expected index %s to exist, exists=%v err=%v", idx, exists, err)
		}
	}
}

func assert000009Enums(ctx context.Context, t *testing.T, env *testutil.TestEnv) {
	t.Helper()
	expectedEnums := []struct {
		enumType string
		label    string
	}{
		{"booking_status_enum", "REFUNDED"},
		{"consultation_status_enum", "REQUIRES_REFUND"},
		{"consultation_status_enum", "REFUNDED"},
		{"ambulance_operational_status_enum", "DISPATCHED"},
	}
	for _, item := range expectedEnums {
		var exists bool
		err := env.PGPool.QueryRow(
			ctx,
			"SELECT EXISTS (SELECT 1 FROM pg_enum e JOIN pg_type t ON e.enumtypid = t.oid WHERE t.typname = $1 AND e.enumlabel = $2)",
			item.enumType, item.label,
		).Scan(&exists)
		if err != nil || !exists {
			t.Fatalf("expected enum value %s.%s to exist, exists=%v err=%v", item.enumType, item.label, exists, err)
		}
	}
}

func TestSeedRejectsUnexpectedProviderID(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	ctx := t.Context()
	if _, err := env.PGPool.Exec(ctx, `INSERT INTO users (id,email,password_hash,full_name,phone_number,role)
 VALUES ('20000000-0000-0000-0000-000000000002','doctor.handoko@bridgecare.id','no-login','Doctor','+6281100000002','DOCTOR');
 INSERT INTO healthcare_providers (user_id,str_number,sip_number,specialization,hourly_rate)
 VALUES ('20000000-0000-0000-0000-000000000002','other-str','other-sip','Doctor',150000)`); err != nil {
		t.Fatal(err)
	}
	if err := database.SeedAll(ctx, env.PGPool); err == nil {
		t.Fatal("seed accepted an unexpected provider ID")
	}
}
