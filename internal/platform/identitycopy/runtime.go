package identitycopy

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bridge-care/backend/internal/platform/events"
)

func Start(ctx context.Context, pool *pgxpool.Pool, natsURL string) (func(), error) {
	return events.Start(ctx, pool, natsURL, Subscriptions()...)
}
