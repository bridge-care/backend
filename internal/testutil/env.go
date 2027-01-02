package testutil

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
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
	return filepath.Join(BackendRoot(), "internal", "testutil", "testdata", "migrations")
}

var (
	sharedOnce   sync.Once
	sharedEnv    *TestEnv
	sharedEnvErr error
)

func SetupTestEnv(t *testing.T) *TestEnv {
	t.Helper()
	dbURL := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	redisURL := strings.TrimSpace(os.Getenv("TEST_REDIS_URL"))
	if (dbURL == "") != (redisURL == "") {
		t.Fatalf("TEST_DATABASE_URL and TEST_REDIS_URL must both be set together")
	}

	if !sharedLifecycle && dbURL == "" {
		return setupContainerEnv(t, true)
	}

	sharedOnce.Do(func() {
		if dbURL != "" && redisURL != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			sharedEnv, sharedEnvErr = connectTestEnv(ctx, dbURL, redisURL, true)
			return
		}
		sharedEnv, sharedEnvErr = setupSharedEnv()
	})
	if sharedEnvErr != nil {
		t.Fatalf("setup shared test env error: %v", sharedEnvErr)
	}
	sharedEnv.ResetState(t)
	return sharedEnv
}

func SetupIsolatedTestEnv(t *testing.T) *TestEnv {
	t.Helper()
	return setupContainerEnv(t, true)
}

func SetupStandaloneTestEnv(t *testing.T) *TestEnv {
	t.Helper()
	return setupContainerEnv(t, false)
}

func (e *TestEnv) truncatePublicTables(ctx context.Context) error {
	for {
		_, err := e.PGPool.Exec(ctx, truncatePublicTablesSQL)
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "40P01" && ctx.Err() == nil {
			continue
		}
		return err
	}
}

func (e *TestEnv) ResetState(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := e.truncatePublicTables(ctx); err != nil {
		t.Fatalf("truncate public tables error: %v", err)
	}
	if err := e.RedisClient.FlushDB(ctx).Err(); err != nil {
		t.Fatalf("flush test redis db error: %v", err)
	}
}
