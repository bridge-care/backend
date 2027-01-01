package events

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/jackc/pgx/v5/pgxpool"
)

func Start(ctx context.Context, pool *pgxpool.Pool, natsURL string, subs ...Subscription) (func(), error) {
	stop, _, err := StartWithHealth(ctx, pool, natsURL, "api", subs...)
	return stop, err
}

func StartWithHealth(ctx context.Context, pool *pgxpool.Pool, natsURL, name string, subs ...Subscription) (func(), func(context.Context) error, error) {
	processor := NewProcessor(pool)
	var check func(context.Context) error
	var natsBus *NATSBus
	var publisher Publisher
	if natsURL == "" {
		if name != "api" {
			return nil, nil, ErrBrokerUnavailable
		}
		publisher = NewLocalBus(processor, subs...)
	} else {
		var err error
		natsBus, err = NewNATSBus(natsURL, "bridgecare-"+name)
		if err != nil {
			return nil, nil, err
		}
		publisher = natsBus
	}

	runCtx, cancel := context.WithCancel(ctx)
	var running sync.WaitGroup
	if natsBus != nil {
		ready := make([]atomic.Bool, len(subs))
		check = func(ctx context.Context) error {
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
	}
	running.Go(func() { NewRelay(pool, publisher).Run(runCtx) })
	return func() {
		cancel()
		running.Wait()
		if natsBus != nil {
			natsBus.Close()
		}
	}, check, nil
}
