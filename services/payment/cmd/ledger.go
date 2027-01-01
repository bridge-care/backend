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
	"github.com/bridge-care/backend/services/payment"
)

func ledgerCommand(args []string) error {
	var run func(context.Context, *pgxpool.Pool) error
	switch strings.Join(args, " ") {
	case "republish ledger":
		run = payment.RepublishLedger
	case "ledger-opening-balance":
		run = payment.InitializeLedgerOpeningBalance
	default:
		return errors.New("expected republish ledger or ledger-opening-balance")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	dbURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if dbURL == "" {
		return errors.New("DATABASE_URL must be configured")
	}
	pool, err := database.NewPostgresPool(ctx, dbURL)
	if err != nil {
		return errors.New("connect payment postgres failed")
	}
	defer pool.Close()
	if err := database.RunServiceMigrations(ctx, pool, os.DirFS("services/payment/migrations")); err != nil {
		return err
	}
	return run(ctx, pool)
}
