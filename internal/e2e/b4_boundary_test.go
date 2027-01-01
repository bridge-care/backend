package e2e

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/bridge-care/backend/internal/testutil"
)

func TestAdminRoutesHaveDomainOwners(t *testing.T) {
	if _, err := os.Stat(filepath.Join(testutil.BackendRoot(), "internal/domain/admin")); !os.IsNotExist(err) {
		t.Errorf("admin still owns cross-domain routes: %v", err)
	}
}

func TestReportingBaselineExists(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	var ready bool
	if err := env.PGPool.QueryRow(t.Context(), `SELECT to_regclass('reporting_orders') IS NOT NULL AND to_regclass('notification_deliveries') IS NOT NULL`).Scan(&ready); err != nil || !ready {
		t.Fatalf("B4 projections and delivery queue are missing: %v", err)
	}
}

func TestEveryDomainQueriesOnlyItsOwnTables(t *testing.T) {
	ownership := map[string]string{
		"auth":         "users user_profiles healthcare_providers",
		"booking":      "home_care_bookings home_care_action_summaries booking_users booking_providers service_catalogs provider_services",
		"consultation": "consultations consultation_messages doctor_schedules consultation_users consultation_providers consultation_files",
		"ambulance":    "ambulance_requests ambulance_fleets ambulance_coverage_areas ambulance_telemetry_locations ambulance_users",
		"payment":      "payments payment_orders payment_webhook_events financial_ledger_entries ledger_opening_balance",
		"reporting":    "reporting_orders reporting_ledger reporting_providers reporting_fleets audit_logs",
		"notification": "notification_users notification_orders notification_deliveries notification_push_receipts device_tokens notification_logs",
		"storage":      "uploaded_files",
		"events":       "inbox outbox dead_events",
	}
	root := testutil.BackendRoot()
	owners := map[string]string{}
	for domain, list := range ownership {
		for _, table := range strings.Fields(list) {
			owners[table] = domain
		}
	}
	sources := os.DirFS(root)
	migrations, err := fs.Glob(sources, "migrations/*.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	creates := regexp.MustCompile(`(?i)\bCREATE TABLE\s+(?:IF NOT EXISTS\s+)?([a-z_]+)`)
	for _, path := range migrations {
		data, err := fs.ReadFile(sources, path)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range creates.FindAllStringSubmatch(string(data), -1) {
			if owners[m[1]] == "" {
				t.Errorf("%s has no owner", m[1])
			}
		}
	}
	refs := regexp.MustCompile(`(?i)\b(?:FROM|JOIN|UPDATE|INTO|TRUNCATE)\s+(?:public\.)?"?([a-z_]+)\b`)
	dir := filepath.Join(root, "internal", "domain")
	err = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		domain := strings.Split(rel, string(filepath.Separator))[0]
		if ownership[domain] == "" {
			t.Errorf("unmapped domain: %s", domain)
		}
		data, err := fs.ReadFile(sources, filepath.ToSlash(filepath.Join("internal", "domain", rel)))
		if err != nil {
			return err
		}
		for _, m := range refs.FindAllStringSubmatch(string(data), -1) {
			if owner := owners[strings.ToLower(m[1])]; owner != "" && owner != domain && owner != "events" {
				t.Errorf("%s queries %s table %s", rel, owner, m[1])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
