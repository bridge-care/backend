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
	"github.com/bridge-care/backend/services/payment"
)

func main() {
	decimal.MarshalJSONWithoutQuotes = true
	if len(os.Args) > 1 {
		if err := ledgerCommand(os.Args[1:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	if err := servicehost.RunStandalone(os.DirFS("services/payment/migrations"), "payment", "28491", func(pool *pgxpool.Pool, cache *redis.Client, cfg *config.Config) servicehost.Module {
		return payment.New(pool, cache, cfg, middleware.Authenticate(token.NewJWKSVerifier(cfg.IdentityJWKSURL), sessionstate.New(cache)))
	}); err != nil {
		os.Exit(1)
	}
}
