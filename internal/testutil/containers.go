package testutil

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"

	"github.com/bridge-care/backend/internal/platform/database"
	platformredis "github.com/bridge-care/backend/internal/platform/redis"
)

var (
	sharedContainers []testcontainers.Container
	sharedLifecycle  bool
)

func Run(m *testing.M) int {
	if _, ok := os.LookupEnv("TESTCONTAINERS_RYUK_DISABLED"); !ok {
		if err := os.Setenv("TESTCONTAINERS_RYUK_DISABLED", "true"); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	cleanStaleTestContainers()
	sharedLifecycle = true
	code := m.Run()
	if sharedEnv != nil {
		sharedEnv.PGPool.Close()
		_ = sharedEnv.RedisClient.Close()
	}
	for _, ctr := range sharedContainers {
		if err := testcontainers.TerminateContainer(ctr); err != nil {
			fmt.Fprintln(os.Stderr, err)
			code = 1
		}
	}
	return code
}

func setupSharedEnv() (*TestEnv, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	return setupContainers(ctx, func(ctr testcontainers.Container) {
		sharedContainers = append(sharedContainers, ctr)
	}, true)
}

func connectTestEnv(ctx context.Context, dbURL, redisURL string, monolith bool) (*TestEnv, error) {
	pgPool, err := database.NewPostgresPool(ctx, dbURL)
	if err != nil {
		return nil, err
	}
	redisClient, err := platformredis.NewRedisClient(ctx, redisURL)
	if err != nil {
		pgPool.Close()
		return nil, err
	}
	if monolith {
		if err := database.RunMigrations(ctx, pgPool, os.DirFS(MigrationsDir())); err != nil {
			_ = redisClient.Close()
			pgPool.Close()
			return nil, err
		}
	}
	return &TestEnv{
		PGPool:      pgPool,
		RedisClient: redisClient,
		DatabaseURL: dbURL,
		RedisURL:    redisURL,
	}, nil
}

func setupContainers(ctx context.Context, cleanup func(testcontainers.Container), monolith bool) (*TestEnv, error) {
	postgres, err := tcpostgres.Run(ctx, "postgis/postgis:16-3.5-alpine",
		tcpostgres.WithDatabase("bridgecare_test"), tcpostgres.WithUsername("postgres"), tcpostgres.WithPassword("postgres"),
		tcpostgres.BasicWaitStrategies(), loopbackPort("5432/tcp", "0"), testContainerLabels())
	cleanup(postgres)
	if err != nil {
		return nil, fmt.Errorf("start postgres testcontainer: %w", err)
	}
	dbURL, err := postgres.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		return nil, err
	}
	redis, err := tcredis.Run(ctx, "redis:8.10-alpine", loopbackPort("6379/tcp", "0"), testContainerLabels())
	cleanup(redis)
	if err != nil {
		return nil, fmt.Errorf("start redis testcontainer: %w", err)
	}
	redisURL, err := redis.ConnectionString(ctx)
	if err != nil {
		return nil, err
	}
	return connectTestEnv(ctx, dbURL, redisURL, monolith)
}

func loopbackPort(port, hostPort string) testcontainers.CustomizeRequestOption {
	return testcontainers.WithHostConfigModifier(func(cfg *container.HostConfig) {
		cfg.PortBindings = network.PortMap{network.MustParsePort(port): {{HostIP: netip.MustParseAddr("127.0.0.1"), HostPort: hostPort}}}
	})
}

func setupContainerEnv(t *testing.T, monolith bool) *TestEnv {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	env, err := setupContainers(ctx, func(ctr testcontainers.Container) { registerContainerCleanup(t, ctr) }, monolith)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		env.PGPool.Close()
		_ = env.RedisClient.Close()
	})
	return env
}

func registerContainerCleanup(t *testing.T, ctr testcontainers.Container) {
	t.Helper()
	t.Cleanup(func() {
		if err := testcontainers.TerminateContainer(ctr); err != nil {
			t.Error(err)
		}
	})
}
