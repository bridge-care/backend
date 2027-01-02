package eventtest

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bridge-care/backend/internal/platform/events"
)

func Start(ctx context.Context, pool *pgxpool.Pool, natsURL string, subs ...events.Subscription) (func(), error) {
	if natsURL != "" {
		stop, _, err := events.StartWithHealth(ctx, pool, natsURL, "api", subs...)
		return stop, err
	}
	bus := events.NewLocalBus(events.NewProcessor(pool), subs...)
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		events.NewRelay(pool, bus).Run(runCtx)
	}()
	return func() {
		cancel()
		<-done
	}, nil
}
