package events

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/jackc/pgx/v5/pgxpool"
)

func StartWithHealth(ctx context.Context, pool *pgxpool.Pool, natsURL, name string, subs ...Subscription) (func(), func(context.Context) error, error) {
	if natsURL == "" {
		return nil, nil, ErrBrokerUnavailable
	}
	natsBus, err := NewNATSBus(natsURL, "bridgecare-"+name)
	if err != nil {
		return nil, nil, err
	}

	processor := NewProcessor(pool)
	runCtx, cancel := context.WithCancel(ctx)
	var running sync.WaitGroup
	ready := make([]atomic.Bool, len(subs))
	check := func(ctx context.Context) error {
		for i, sub := range subs {
			if !ready[i].Load() {
				return fmt.Errorf("consumer %s is not running", sub.Consumer)
			}
		}
		return natsBus.ping(ctx)
	}
	for i, sub := range subs {
		running.Go(func() { natsBus.runConsumer(runCtx, processor, sub, ready[i].Store) })
	}
	running.Go(func() { NewRelay(pool, natsBus).Run(runCtx) })
	return func() {
		cancel()
		running.Wait()
		natsBus.Close()
	}, check, nil
}
