package identitycopy

import (
	"context"
	"sync"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bridge-care/backend/internal/platform/events"
)

func Start(ctx context.Context, pool *pgxpool.Pool, natsURL string) (func(), error) {
	processor := events.NewProcessor(pool)
	subs := Subscriptions()
	var natsBus *events.NATSBus
	var publisher events.Publisher
	if natsURL == "" {
		publisher = events.NewLocalBus(processor, subs...)
	} else {
		var err error
		natsBus, err = events.NewNATSBus(natsURL, "bridgecare-api")
		if err != nil {
			return nil, err
		}
		publisher = natsBus
	}

	runCtx, cancel := context.WithCancel(ctx)
	var running sync.WaitGroup
	if natsBus != nil {
		for _, sub := range subs {
			running.Go(func() { natsBus.Consume(runCtx, processor, sub) })
		}
	}
	running.Go(func() { events.NewRelay(pool, publisher).Run(runCtx) })
	return func() {
		cancel()
		running.Wait()
		if natsBus != nil {
			natsBus.Close()
		}
	}, nil
}
