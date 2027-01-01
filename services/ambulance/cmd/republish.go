package main

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/services/ambulance"
)

func republishCommand(args []string) error {
	var run func(context.Context, *pgxpool.Pool) error
	switch strings.Join(args, " ") {
	case "republish orders":
		run = ambulance.RepublishOrders
	case "republish fleets":
		run = ambulance.RepublishFleets
	default:
		return errors.New("expected republish orders or republish fleets")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	dbURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if dbURL == "" {
		return errors.New("DATABASE_URL must be configured")
	}
	pool, err := database.NewPostgresPool(ctx, dbURL)
	if err != nil {
		return errors.New("connect ambulance postgres failed")
	}
	defer pool.Close()
	if err := database.RunServiceMigrations(ctx, pool, os.DirFS(migrationsDir)); err != nil {
		return err
	}
	return run(ctx, pool)
}
