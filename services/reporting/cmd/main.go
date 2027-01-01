package main

import (
	"os"

	"github.com/jackc/pgx/v5/pgxpool"
	goredis "github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/platform/servicehost"
	"github.com/bridge-care/backend/internal/platform/sessionstate"
	"github.com/bridge-care/backend/internal/platform/token"
	"github.com/bridge-care/backend/services/reporting"
)

func main() {
	decimal.MarshalJSONWithoutQuotes = true
	if err := servicehost.RunStandalone(reporting.Migrations(), "reporting", "28490", func(pool *pgxpool.Pool, cache *goredis.Client, cfg *config.Config) servicehost.Module {
		return reporting.New(pool, middleware.Authenticate(token.NewJWKSVerifier(cfg.IdentityJWKSURL), sessionstate.New(cache)))
	}); err != nil {
		os.Exit(1)
	}
}
