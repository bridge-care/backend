package main

import (
	"os"

	"github.com/jackc/pgx/v5/pgxpool"
	goredis "github.com/redis/go-redis/v9"

	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/servicehost"
	"github.com/bridge-care/backend/services/notification"
)

func main() {
	if err := servicehost.RunStandalone(notification.Migrations(), "notification", "28489", func(pool *pgxpool.Pool, _ *goredis.Client, cfg *config.Config) servicehost.Module {
		return notification.New(pool, cfg, nil)
	}); err != nil {
		os.Exit(1)
	}
}
