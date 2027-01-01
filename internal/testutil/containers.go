package testutil

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"

	"github.com/bridge-care/backend/internal/platform/database"
	platformredis "github.com/bridge-care/backend/internal/platform/redis"
)

func setupSharedEnv() (*TestEnv, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	dbURL, err := startSharedPostgresContainer(ctx)
	if err != nil {
		return nil, err
	}
	redisURL, err := startSharedRedisContainer(ctx)
	if err != nil {
		return nil, err
	}
	return connectAndMigrate(ctx, dbURL, redisURL)
}

func connectAndMigrate(ctx context.Context, dbURL, redisURL string) (*TestEnv, error) {
	pgPool, err := database.NewPostgresPool(ctx, dbURL)
	if err != nil {
		return nil, err
	}
	redisClient, err := platformredis.NewRedisClient(ctx, redisURL)
	if err != nil {
		pgPool.Close()
		return nil, err
	}
	if err := database.RunMigrations(ctx, pgPool, os.DirFS(MigrationsDir())); err != nil {
		_ = redisClient.Close()
		pgPool.Close()
		return nil, err
	}
	return &TestEnv{
		PGPool:      pgPool,
		RedisClient: redisClient,
		DatabaseURL: dbURL,
		RedisURL:    redisURL,
	}, nil
}

func startSharedPostgresContainer(ctx context.Context) (string, error) {
	ctr, err := tcpostgres.Run(
		ctx,
		"postgis/postgis:16-3.5-alpine",
		tcpostgres.WithDatabase("bridgecare_test"),
		tcpostgres.WithUsername("postgres"),
		tcpostgres.WithPassword("postgres"),
		tcpostgres.BasicWaitStrategies(),
	)
	if err != nil {
		return "", err
	}
	return ctr.ConnectionString(ctx, "sslmode=disable")
}

func startSharedRedisContainer(ctx context.Context) (string, error) {
	ctr, err := tcredis.Run(ctx, "redis:8.10-alpine")
	if err != nil {
		return "", err
	}
	return ctr.ConnectionString(ctx)
}

func setupContainerEnv(t *testing.T) *TestEnv {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	dbURL := startPostgresContainer(ctx, t)
	redisURL := startRedisContainer(ctx, t)

	pgPool, err := database.NewPostgresPool(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect container postgres error: %v", err)
	}
	t.Cleanup(pgPool.Close)

	redisClient, err := platformredis.NewRedisClient(ctx, redisURL)
	if err != nil {
		t.Fatalf("connect container redis error: %v", err)
	}
	t.Cleanup(func() {
		_ = redisClient.Close()
	})

	if err := database.RunMigrations(ctx, pgPool, os.DirFS(MigrationsDir())); err != nil {
		t.Fatalf("run migrations on container postgres error: %v", err)
	}

	return &TestEnv{
		PGPool:      pgPool,
		RedisClient: redisClient,
		DatabaseURL: dbURL,
		RedisURL:    redisURL,
	}
}

func startPostgresContainer(ctx context.Context, t *testing.T) string {
	t.Helper()
	ctr, err := tcpostgres.Run(
		ctx,
		"postgis/postgis:16-3.5-alpine",
		tcpostgres.WithDatabase("bridgecare_test"),
		tcpostgres.WithUsername("postgres"),
		tcpostgres.WithPassword("postgres"),
		tcpostgres.BasicWaitStrategies(),
	)
	if err != nil {
		t.Fatalf("start postgres testcontainer error: %v", err)
	}
	t.Cleanup(func() {
		_ = testcontainers.TerminateContainer(ctr)
	})

	dbURL, err := ctr.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatalf("read postgres container connection string error: %v", err)
	}
	return dbURL
}

func startRedisContainer(ctx context.Context, t *testing.T) string {
	t.Helper()
	ctr, err := tcredis.Run(ctx, "redis:8.10-alpine")
	if err != nil {
		t.Fatalf("start redis testcontainer error: %v", err)
	}
	t.Cleanup(func() {
		_ = testcontainers.TerminateContainer(ctr)
	})

	redisURL, err := ctr.ConnectionString(ctx)
	if err != nil {
		t.Fatalf("read redis container connection string error: %v", err)
	}
	return redisURL
}
