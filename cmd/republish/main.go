package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/platform/republish"
)

func main() {
	only := flag.String("only", "", "comma-separated snapshots: users, providers, files, orders, fleets, ledger (default: all)")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, config.Load(), *only); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, cfg *config.Config, only string) error {
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("invalid republish configuration: %w", err)
	}
	pool, err := database.NewPostgresPool(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("connect republish to postgres: %w", err)
	}
	defer pool.Close()
	return republish.Run(ctx, pool, only)
}
