package main

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/platform/identitycopy"
)

func republishCommand(args []string) error {
	if len(args) > 2 || args[0] != "republish" {
		return errors.New("expected republish [users,providers,files]")
	}
	var only string
	if len(args) == 2 {
		only = args[1]
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	dbURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if dbURL == "" {
		return errors.New("DATABASE_URL must be configured")
	}
	pool, err := database.NewPostgresPool(ctx, dbURL)
	if err != nil {
		return errors.New("connect identity postgres failed")
	}
	defer pool.Close()
	if err := database.RunServiceMigrations(ctx, pool, os.DirFS(migrationsDir)); err != nil {
		return err
	}
	return identitycopy.Republish(ctx, pool, only)
}
