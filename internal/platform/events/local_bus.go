package events

import (
	"context"
	"errors"
	"log/slog"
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
	matched := false
	for _, sub := range b.subscriptions {
		if !sub.accepts(event) {
			continue
		}
		matched = true
		if err := b.processor.Process(ctx, sub, event, attempt); err != nil {
			failures = append(failures, err)
		}
	}
	if !matched {
		slog.Debug("event_no_subscriber", slog.String("subject", event.Subject()), slog.String("event_id", event.ID.String()))
	}
	return errors.Join(failures...)
}
