package servicehost

import (
	"context"
	"io/fs"
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"
	goredis "github.com/redis/go-redis/v9"

	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/logger"
	"github.com/bridge-care/backend/internal/platform/middleware"
)

func RunStandalone(migrations fs.FS, name, port string, wire func(*pgxpool.Pool, *goredis.Client, *config.Config) Module) error {
	cfg, err := config.LoadService(name, port)
	if err != nil {
		slog.Error("invalid service configuration", "error", err.Error())
		return err
	}
	logger.Setup(cfg.AppEnv)
	if name == "notification" && !cfg.IsDevOrTest() && cfg.SMTPHost == "" {
		logger.Warn("email notifications disabled: SMTP_HOST is not configured")
	}
	err = Run(name, migrations, cfg, func(pool *pgxpool.Pool, cache *goredis.Client, natsCheck func(context.Context) error) (http.Handler, Module) {
		module := wire(pool, cache, cfg)
		module.TrustedProxies = cfg.TrustedProxies
		checks := map[string]func(context.Context) error{"postgres": pool.Ping, "nats": natsCheck}
		if cache != nil {
			checks["redis"] = func(ctx context.Context) error { return cache.Ping(ctx).Err() }
		}
		if name == "identity" {
			return Router(module, cfg.CookieSecure, checks, middleware.CORS(cfg.AllowedOrigins)), module
		}
		return Router(module, !cfg.IsDevOrTest(), checks), module
	})
	if err != nil {
		logger.Error("service startup or shutdown failed", "error", err.Error())
	}
	return err
}
