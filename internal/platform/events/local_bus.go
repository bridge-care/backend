package events

import (
	"context"
	"errors"
)

type LocalBus struct {
	processor     *Processor
	subscriptions []Subscription
}

func NewLocalBus(processor *Processor, subscriptions ...Subscription) *LocalBus {
	return &LocalBus{processor: processor, subscriptions: subscriptions}
}

func (b *LocalBus) Publish(ctx context.Context, event Event, attempt int) error {
	var failures []error
	for _, sub := range b.subscriptions {
		if !sub.accepts(event) {
			continue
		}
		if err := b.processor.Process(ctx, sub, event, attempt); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}
