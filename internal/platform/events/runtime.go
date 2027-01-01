package events

import (
	"context"
	"sync"

	"github.com/jackc/pgx/v5/pgxpool"
)

func Start(ctx context.Context, pool *pgxpool.Pool, natsURL string, subs ...Subscription) (func(), error) {
	processor := NewProcessor(pool)
	var natsBus *NATSBus
	var publisher Publisher
	if natsURL == "" {
		publisher = NewLocalBus(processor, subs...)
	} else {
		var err error
		natsBus, err = NewNATSBus(natsURL, "bridgecare-api")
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
	running.Go(func() { NewRelay(pool, publisher).Run(runCtx) })
	return func() {
		cancel()
		running.Wait()
		if natsBus != nil {
			natsBus.Close()
		}
	}, nil
}
