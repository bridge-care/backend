package e2e_test

import (
	"context"
	"os/exec"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bridge-care/backend/internal/testutil"
)

func TestStandaloneBookingSeed(t *testing.T) {
	env := testutil.SetupIsolatedTestEnv(t)
	pool, dsn := testutil.CreateDatabase(t, env, "booking")
	dir := t.TempDir()
	binary := buildServiceBinary(t, dir, "booking", "./services/booking/cmd")
	for _, environment := range []string{"production", "staging"} {
		out, err := invokeSeed(t.Context(), binary, testutil.BackendRoot(), []string{"APP_ENV=" + environment, "DATABASE_URL=" + dsn})
		if err == nil || !strings.Contains(string(out), "development and test") {
			t.Fatalf("%s: expected environment rejection, got %v: %s", environment, err, out)
		}
	}
	verifyServiceSeed(t, binary, testutil.BackendRoot(), []string{"APP_ENV=test", "DATABASE_URL=" + dsn}, pool, `SELECT count(*) FROM provider_services`, 3)
}

func invokeSeed(ctx context.Context, binary, dir string, env []string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, binary, "seed")
	cmd.Dir, cmd.Env = dir, env
	return cmd.CombinedOutput()
}

func verifyServiceSeed(t *testing.T, binary, dir string, env []string, pool *pgxpool.Pool, countSQL string, want int) {
	t.Helper()
	for range 2 {
		out, err := invokeSeed(t.Context(), binary, dir, env)
		if err != nil {
			t.Fatalf("seed failed: %v: %s", err, out)
		}
		if len(out) != 0 {
			t.Fatalf("seed unexpectedly wrote %d bytes", len(out))
		}
		var got int
		if err := pool.QueryRow(t.Context(), countSQL).Scan(&got); err != nil || got != want {
			t.Fatalf("seed row count: %d, want %d: %v", got, want, err)
		}
	}
}
