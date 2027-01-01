package main

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/services/consultation"
)

func republishCommand(args []string) error {
	if len(args) != 2 || args[0] != "republish" || (args[1] != "orders" && args[1] != "attachments") {
		return errors.New("expected republish orders or republish attachments")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	dbURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if dbURL == "" {
		return errors.New("DATABASE_URL must be configured")
	}
	pool, err := database.NewPostgresPool(ctx, dbURL)
	if err != nil {
		return errors.New("connect consultation postgres failed")
	}
	defer pool.Close()
	if err := database.RunServiceMigrations(ctx, pool, os.DirFS("services/consultation/migrations")); err != nil {
		return err
	}
	if args[1] == "attachments" {
		return consultation.RepublishAttachments(ctx, pool)
	}
	return consultation.RepublishOrders(ctx, pool)
}
