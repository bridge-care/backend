package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/platform/events"
	"github.com/bridge-care/backend/internal/republish"
)

func main() {
	only := flag.String("only", "", "comma-separated snapshots: users, providers, files, orders, fleets, ledger, attachments (default: all)")
	relay := flag.Bool("relay", false, "run only the source outbox relay after queuing snapshots (requires NATS_URL; stop with Ctrl-C)")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, config.Load(), *only, *relay); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, cfg *config.Config, only string, relay bool) error {
	if relay && cfg.NATSURL == "" {
		return errors.New("NATS_URL must be configured for -relay")
	}
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("invalid republish configuration: %w", err)
	}
	if cfg.PaymentGRPCAddr != "" {
		if only == "" {
			only = "users,providers,files,orders,fleets,attachments"
		}
		for _, name := range strings.Split(only, ",") {
			if strings.TrimSpace(name) == "ledger" {
				return errors.New("republish ledger from the payment binary in split mode")
			}
		}
	}
	pool, err := database.NewPostgresPool(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("connect republish to postgres: %w", err)
	}
	defer pool.Close()
	if err := republish.Run(ctx, pool, only); err != nil || !relay {
		return err
	}
	stop, _, err := events.StartWithHealth(ctx, pool, cfg.NATSURL, "republish")
	if err != nil {
		return errors.New("republish relay initialization failed")
	}
	defer stop()
	<-ctx.Done()
	return nil
}
