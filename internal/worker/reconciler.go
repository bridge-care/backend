package worker

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/bridge-care/backend/internal/domain/booking"
)

type Runner struct {
	pool  *pgxpool.Pool
	redis *redis.Client
}

func NewRunner(pool *pgxpool.Pool, cache *redis.Client) *Runner {
	return &Runner{pool: pool, redis: cache}
}

func (r *Runner) Run(ctx context.Context) {
	r.RunReconciliation(ctx)
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.RunReconciliation(ctx)
		}
	}
}

func (r *Runner) RunReconciliation(ctx context.Context) {
	if r.pool != nil {
		r.ReconcileExpiredOrders(ctx)
	}
}

func (r *Runner) ReconcileExpiredOrders(ctx context.Context) {
	if err := booking.NewRepository(r.pool).ExpirePending(ctx, r.redis); err != nil {
		slog.Error("worker_reconciliation_failed", "job", "expire_bookings", "error", err.Error())
	}
}
