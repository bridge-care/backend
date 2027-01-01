package consultation

import (
	"context"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/identitycopy"
	"github.com/bridge-care/backend/internal/platform/realtime"
	"github.com/bridge-care/backend/internal/platform/servicehost"
)

func New(pool *pgxpool.Pool, cache *redis.Client, cfg *config.Config, auth func(http.Handler) http.Handler, initiator PaymentInitiator) servicehost.Module {
	broker := realtime.NewBroker(cache)
	service := NewService(NewRepository(pool), cache, initiator, broker, cfg)
	hub := NewHub(service, broker, cfg.AllowedOrigins)
	handler := NewHandler(service, hub)
	return servicehost.Module{
		Routes: func(r chi.Router) {
			handler.RegisterRoutes(r, servicehost.OrderIdempotency(auth, cache, "/api/v1/consultations"))
		},
		Start:         servicehost.PaymentStart(cfg, &service.paymentInitiator),
		Subscriptions: append(identitycopy.Subscriptions("consultation_identity"), PaymentSubscription()),
		Jobs: []func(context.Context){newScheduler(pool, cache, broker).Run, func(ctx context.Context) {
			stop := context.AfterFunc(ctx, hub.cancel)
			defer stop()
			hub.Run()
		}},
	}
}
