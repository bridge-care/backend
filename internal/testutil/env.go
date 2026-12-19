package testutil

import (
	"context"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	goredis "github.com/redis/go-redis/v9"
)

const truncatePublicTablesSQL = `
DO $$
DECLARE
	stmt TEXT;
BEGIN
	SELECT 'TRUNCATE TABLE ' || string_agg(quote_ident(tablename), ', ') || ' RESTART IDENTITY CASCADE'
	INTO stmt
	FROM pg_tables
	WHERE schemaname = 'public'
	  AND tablename NOT IN ('schema_migrations', 'spatial_ref_sys');
	IF stmt IS NOT NULL THEN
		EXECUTE stmt;
	END IF;
END $$;
`

type TestEnv struct {
	PGPool      *pgxpool.Pool
	RedisClient *goredis.Client
	DatabaseURL string
	RedisURL    string
}

func BackendRoot() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return "."
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func MigrationsDir() string {
	return filepath.Join(BackendRoot(), "migrations")
}

func SetupTestEnv(t *testing.T) *TestEnv {
	t.Helper()
	return setupContainerEnv(t)
}

func (e *TestEnv) ResetState(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if _, err := e.PGPool.Exec(ctx, truncatePublicTablesSQL); err != nil {
		t.Fatalf("truncate public tables error: %v", err)
	}
	if err := e.RedisClient.FlushDB(ctx).Err(); err != nil {
		t.Fatalf("flush test redis db error: %v", err)
	}
}
