package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/platform/logger"
	"github.com/bridge-care/backend/internal/platform/realtime"
	goredis "github.com/bridge-care/backend/internal/platform/redis"
	"github.com/bridge-care/backend/internal/worker"
)

func main() {
	cfg := config.Load()
	logger.Setup(cfg.AppEnv)
	if err := cfg.Validate(); err != nil {
		logger.Error("worker invalid application configuration", "error", err.Error())
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pgPool, err := database.NewPostgresPool(ctx, cfg.DatabaseURL)
	if err != nil {
		logger.Error("worker failed to connect postgres", "error", err.Error())
		os.Exit(1)
	}
	defer pgPool.Close()

	redisClient, err := goredis.NewRedisClient(ctx, cfg.RedisURL)
	if err != nil {
		pgPool.Close()
		logger.Error("worker failed to connect redis", "error", err.Error())
		os.Exit(1)
	}
	defer func() {
		if closeErr := redisClient.Close(); closeErr != nil {
			logger.Warn("worker redis close error", "error", closeErr.Error())
		}
	}()

	logger.Info("bridge care background worker started")
	runner := worker.NewRunner(pgPool, redisClient, realtime.NewBroker(redisClient))
	runner.Run(ctx)
	logger.Info("bridge care background worker exited gracefully")
}
