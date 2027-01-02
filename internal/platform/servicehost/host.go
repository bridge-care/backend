package servicehost

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	goredis "github.com/redis/go-redis/v9"

	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/platform/events"
	"github.com/bridge-care/backend/internal/platform/logger"
	"github.com/bridge-care/backend/internal/platform/redis"
	"github.com/bridge-care/backend/internal/platform/tracing"
)

type Module struct {
	TrustedProxies []netip.Prefix
	Routes         func(chi.Router)
	Subscriptions  []events.Subscription
	Jobs           []func(context.Context)
	Start          func() (func(), error)
	Checks         map[string]func(context.Context) error
}

type Assemble func(*pgxpool.Pool, *goredis.Client, func(context.Context) error) (http.Handler, Module)

func Run(name string, migrations fs.FS, cfg *config.Config, assemble Assemble) error {
	if name != "api" && cfg.NATSURL == "" {
		return errors.New("NATS_URL must be configured")
	}
	ctx := context.Background()
	stopCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	pool, err := database.NewPostgresPool(stopCtx, cfg.DatabaseURL)
	if err != nil {
		return startupFailure("postgres initialization failed", err)
	}
	defer pool.Close()
	stopTracing, err := tracing.Setup(stopCtx, "bridgecare-"+name, cfg.OTLPTracesEndpoint)
	if err != nil {
		return startupFailure("tracing initialization failed", err)
	}
	defer func() {
		flushCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if err := stopTracing(flushCtx); err != nil {
			logger.Warn("tracing shutdown failed")
		}
	}()
	migrate := database.RunServiceMigrations
	if name == "api" {
		migrate = database.RunMigrations
	}
	if err := migrate(stopCtx, pool, migrations); err != nil {
		return startupFailure("database migrations failed", err)
	}
	cache, err := connectRedis(stopCtx, cfg.RedisURL)
	if err != nil {
		return err
	}
	if cache != nil {
		defer func() { _ = cache.Close() }()
	}
	var natsCheck func(context.Context) error
	router, module := assemble(pool, cache, func(ctx context.Context) error {
		if natsCheck == nil {
			return events.ErrBrokerUnavailable
		}
		return natsCheck(ctx)
	})
	stopEvents, check, err := events.StartWithHealth(ctx, pool, cfg.NATSURL, name, module.Subscriptions...)
	if err != nil {
		return startupFailure("application events initialization failed", err)
	}
	natsCheck = check
	defer stopEvents()
	if module.Start != nil {
		stopModule, err := module.Start()
		if err != nil {
			return startupFailure("service listener initialization failed", err)
		}
		defer stopModule()
	}
	defer startJobs(ctx, module.Jobs)()
	return Serve(stopCtx, cfg.HTTPHost, cfg.HTTPPort, router)
}

func connectRedis(ctx context.Context, url string) (*goredis.Client, error) {
	if url == "" {
		return nil, nil
	}
	cache, err := redis.NewRedisClient(ctx, url)
	if err != nil {
		return nil, startupFailure("redis initialization failed", err)
	}
	return cache, nil
}

func startJobs(ctx context.Context, jobs []func(context.Context)) func() {
	runCtx, cancel := context.WithCancel(ctx)
	var running sync.WaitGroup
	for _, job := range jobs {
		running.Go(func() { job(runCtx) })
	}
	return func() { cancel(); running.Wait() }
}
