package main

import (
	"log"
	"os"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/servicehost"
	"github.com/bridge-care/backend/internal/platform/swagger"
	"github.com/bridge-care/backend/internal/platform/token"
	"github.com/bridge-care/backend/services/identity"
)

const migrationsDir = "services/identity/migrations"

func main() {
	decimal.MarshalJSONWithoutQuotes = true
	if len(os.Args) > 1 {
		if err := servicehost.RunCommand(os.Args[1:], os.DirFS(migrationsDir), "identity", republishCommand); err != nil {
			log.Fatal(err)
		}
		return
	}
	if err := servicehost.RunStandalone(os.DirFS(migrationsDir), "identity", "28496", wireIdentity); err != nil {
		os.Exit(1)
	}
}

func wireIdentity(pool *pgxpool.Pool, cache *redis.Client, cfg *config.Config) servicehost.Module {
	signer, err := token.NewSigner(cfg.JWTSigningKey, cfg.IsDevOrTest())
	if err != nil {
		return servicehost.Module{Start: func() (func(), error) { return nil, err }}
	}
	module := identity.New(pool, cache, cfg, signer)
	routes := module.Routes
	module.Routes = func(r chi.Router) {
		swagger.RegisterRoutes(r, cfg.SwaggerEnabled)
		routes(r)
	}
	return module
}
