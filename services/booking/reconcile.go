package booking

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/bridge-care/backend/internal/platform/ordersaga"
)

func (r *Repository) runExpiry(ctx context.Context, cache *redis.Client) {
	r.reconcileExpired(ctx, cache)
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.reconcileExpired(ctx, cache)
		}
	}
}

func (r *Repository) reconcileExpired(ctx context.Context, cache *redis.Client) {
	if err := r.ExpirePending(ctx, cache); err != nil {
		slog.Error("booking_expire_pending_failed", "error", err.Error())
	}
}

func RepublishOrders(ctx context.Context, pool *pgxpool.Pool) error {
	return ordersaga.Booking.Republish(ctx, pool)
}
