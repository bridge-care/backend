package payment

import (
	"context"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/platform/servicehost"
)

func New(pool *pgxpool.Pool, cache *redis.Client, cfg *config.Config, auth func(http.Handler) http.Handler) servicehost.Module {
	repo := NewRepository(pool)
	service := NewService(repo, cfg, cache)
	handler := NewHandler(service)
	idem := middleware.Idempotency(cache, 24*time.Hour)
	grpcStopped := make(chan struct{})
	return servicehost.Module{
		Routes: func(r chi.Router) {
			handler.RegisterRoutes(r, auth)
			handler.RegisterAdminRoutes(r, func(next http.Handler) http.Handler { return auth(idem(next)) })
		},
		Subscriptions: Subscriptions(),
		Jobs:          []func(context.Context){repo.RunReconciliation},
		Start:         func() (func(), error) { return startGRPC(cfg, service, grpcStopped) },
		Checks:        map[string]func(context.Context) error{"grpc": grpcListenerCheck(grpcStopped)},
	}
}
