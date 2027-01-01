package ambulance

import (
	"context"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/identitycopy"
	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/platform/paymentclient"
	"github.com/bridge-care/backend/internal/platform/realtime"
	"github.com/bridge-care/backend/internal/platform/servicehost"
)

func New(pool *pgxpool.Pool, cache *redis.Client, cfg *config.Config, auth func(http.Handler) http.Handler, initiator PaymentInitiator) servicehost.Module {
	broker := realtime.NewBroker(cache)
	service := NewService(NewRepository(pool), cache, initiator, broker, cfg)
	hub := NewHub(service, broker, cfg.AllowedOrigins)
	handler := NewHandler(service, hub)
	idem := middleware.Idempotency(cache, 24*time.Hour)
	module := servicehost.Module{
		Routes: func(r chi.Router) {
			handler.RegisterRoutes(r, func(next http.Handler) http.Handler {
				create := idem(next)
				return auth(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					if req.Method == http.MethodPost && req.URL.Path == "/api/v1/ambulance/requests" {
						create.ServeHTTP(w, req)
						return
					}
					next.ServeHTTP(w, req)
				}))
			})
			handler.RegisterAdminRoutes(r, auth)
		},
		Subscriptions: append(identitycopy.Subscriptions("ambulance_identity"), PaymentSubscription()),
		Jobs: []func(context.Context){service.RunBilling, func(ctx context.Context) {
			stop := context.AfterFunc(ctx, hub.cancel)
			defer stop()
			hub.Run()
		}},
	}
	if initiator == nil {
		module.Start = func() (func(), error) {
			client, err := paymentclient.New(cfg.PaymentGRPCAddr, cfg.PaymentTokens)
			if err != nil {
				return nil, err
			}
			service.paymentInitiator = client
			return func() { _ = client.Close() }, nil
		}
	}
	return module
}
