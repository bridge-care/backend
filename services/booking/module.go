package booking

import (
	"context"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/identitycopy"
	"github.com/bridge-care/backend/internal/platform/servicehost"
)

func New(pool *pgxpool.Pool, cache *redis.Client, cfg *config.Config, auth func(http.Handler) http.Handler, initiator PaymentInitiator) servicehost.Module {
	repo := NewRepository(pool)
	service := NewService(repo, cache, initiator)
	service.SetAuditLogger(audit.NewAuditService(pool, "booking"))
	handler := NewHandler(service)
	return servicehost.Module{
		Routes: func(r chi.Router) {
			handler.RegisterRoutes(r, servicehost.OrderIdempotency(auth, cache, "/api/v1/bookings"))
			handler.RegisterAdminRoutes(r, auth)
		},
		Subscriptions: append(identitycopy.Subscriptions("booking_identity"), PaymentSubscription(cache)),
		Jobs:          []func(context.Context){func(ctx context.Context) { repo.runExpiry(ctx, cache) }},
		Start:         servicehost.PaymentStart(cfg, &service.paymentInitiator),
	}
}
