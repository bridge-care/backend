package architecture

import (
	"os"
	"path/filepath"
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
		t.Fatalf("Reporting projections and delivery queue are missing: %v", err)
	}
}
