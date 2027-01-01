package main

import (
	"log"
	"os"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/platform/servicehost"
	"github.com/bridge-care/backend/internal/platform/sessionstate"
	"github.com/bridge-care/backend/internal/platform/token"
	"github.com/bridge-care/backend/services/ambulance"
)

const migrationsDir = "services/ambulance/migrations"

func main() {
	decimal.MarshalJSONWithoutQuotes = true
	if len(os.Args) > 1 {
		if err := servicehost.RunCommand(os.Args[1:], os.DirFS(migrationsDir), "ambulance", republishCommand); err != nil {
			log.Fatal(err)
		}
		return
	}
	if err := servicehost.RunStandalone(os.DirFS(migrationsDir), "ambulance", "28493", func(pool *pgxpool.Pool, cache *redis.Client, cfg *config.Config) servicehost.Module {
		auth := middleware.Authenticate(token.NewJWKSVerifier(cfg.IdentityJWKSURL), sessionstate.New(cache))
		return ambulance.New(pool, cache, cfg, auth, nil)
	}); err != nil {
		os.Exit(1)
	}
}
