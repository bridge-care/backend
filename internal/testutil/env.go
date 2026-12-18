package testutil

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	goredis "github.com/redis/go-redis/v9"

	"github.com/bridge-care/backend/internal/platform/config"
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
	loadBackendDotEnv()

	dbURL := os.Getenv("TEST_DATABASE_URL")
	redisURL := os.Getenv("TEST_REDIS_URL")
	if dbURL != "" && redisURL != "" {
		return setupSharedEnv(t, dbURL, redisURL)
	}
	if dbURL != "" || redisURL != "" {
		t.Fatalf("TEST_DATABASE_URL and TEST_REDIS_URL must both be set or both empty")
	}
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

func loadBackendDotEnv() {
	root, err := os.OpenRoot(BackendRoot())
	if err != nil {
		return
	}
	defer func() {
		_ = root.Close()
	}()

	data, err := root.ReadFile(".env")
	if err != nil {
		return
	}
	config.ApplyDotEnvBytes(data)
}
