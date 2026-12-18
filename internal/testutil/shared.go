package testutil

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	goredis "github.com/redis/go-redis/v9"

	"github.com/bridge-care/backend/internal/platform/database"
	platformredis "github.com/bridge-care/backend/internal/platform/redis"
)

const testAdvisoryLockID int64 = 88442211

func setupSharedEnv(t *testing.T, dbURL string, redisURL string) *TestEnv {
	t.Helper()
	validateSharedTargets(t, dbURL, redisURL)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	lockConn := acquireAdvisoryLock(ctx, t, dbURL)

	pgPool, err := database.NewPostgresPool(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect shared test postgres error: %v", err)
	}
	t.Cleanup(pgPool.Close)

	redisClient, err := platformredis.NewRedisClient(ctx, redisURL)
	if err != nil {
		t.Fatalf("connect shared test redis error: %v", err)
	}
	t.Cleanup(func() {
		_ = redisClient.Close()
	})

	if err := database.RunMigrations(ctx, pgPool, MigrationsDir()); err != nil {
		t.Fatalf("run migrations on shared test postgres error: %v", err)
	}

	env := &TestEnv{
		PGPool:      pgPool,
		RedisClient: redisClient,
		DatabaseURL: dbURL,
		RedisURL:    redisURL,
	}
	env.ResetState(t)
	registerAdvisoryUnlock(t, lockConn)
	return env
}

func validateSharedTargets(t *testing.T, dbURL string, redisURL string) {
	t.Helper()
	parsedDB, err := url.Parse(dbURL)
	if err != nil {
		t.Fatalf("invalid TEST_DATABASE_URL: %v", err)
	}
	dbName := strings.TrimPrefix(parsedDB.Path, "/")
	if !strings.Contains(dbName, "_test") {
		t.Fatalf("TEST_DATABASE_URL database %q must contain _test", dbName)
	}

	opt, err := goredis.ParseURL(redisURL)
	if err != nil {
		t.Fatalf("invalid TEST_REDIS_URL: %v", err)
	}
	if opt.DB == 0 || opt.DB == 7 {
		t.Fatalf("TEST_REDIS_URL DB index %d is forbidden (must not be 0 or 7)", opt.DB)
	}
}

func acquireAdvisoryLock(ctx context.Context, t *testing.T, dbURL string) *pgx.Conn {
	t.Helper()
	conn, err := pgx.Connect(ctx, dbURL)
	if err != nil {
		t.Fatalf("open lock connection error: %v", err)
	}
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", testAdvisoryLockID); err != nil {
		_ = conn.Close(ctx)
		t.Fatalf("acquire test advisory lock error: %v", err)
	}
	return conn
}

func registerAdvisoryUnlock(t *testing.T, conn *pgx.Conn) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = conn.Exec(ctx, "SELECT pg_advisory_unlock($1)", testAdvisoryLockID)
		_ = conn.Close(ctx)
	})
}
