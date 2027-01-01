package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

const (
	identityRetention  = 3 * 24 * time.Hour
	defaultRetention   = 30 * 24 * time.Hour
	consumerAckWait    = 45 * time.Second
	consumerRetryWait  = 2 * time.Second
	natsSetupTimeout   = 10 * time.Second
	natsPublishTimeout = 10 * time.Second
)

type NATSBus struct {
	conn    *nats.Conn
	js      jetstream.JetStream
	mu      sync.Mutex
	streams map[string]bool
}

func NewNATSBus(url, clientName string) (*NATSBus, error) {
	conn, err := nats.Connect(
		url,
		nats.Name(clientName),
		nats.RetryOnFailedConnect(true),
		nats.MaxReconnects(-1),
		nats.ReconnectWait(consumerRetryWait),
	)
	if err != nil {
		return nil, fmt.Errorf("connect nats error: %w", err)
	}
	js, err := jetstream.New(conn)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("create jetstream client error: %w", err)
	}
	return &NATSBus{conn: conn, js: js, streams: make(map[string]bool)}, nil
}

func (b *NATSBus) Close() {
	b.conn.Close()
}

func (b *NATSBus) Healthy() bool {
	return b.conn.IsConnected()
}

func (b *NATSBus) ping(ctx context.Context) error {
	if !b.Healthy() {
		return ErrBrokerUnavailable
	}
	_, err := b.js.AccountInfo(ctx)
	return err
}

func (b *NATSBus) Publish(ctx context.Context, event Event, _ int) error {
	if !b.Healthy() {
		return ErrBrokerUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, natsPublishTimeout)
	defer cancel()
	if err := b.ensureStream(ctx, event.Source); err != nil {
		return b.publishFailure(err)
	}
	data, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("marshal event envelope error: %w", err)
	}
	if _, err := b.js.Publish(ctx, event.Subject(), data, jetstream.WithMsgID(event.ID.String())); err != nil {
		b.forgetStream(event.Source)
		return b.publishFailure(fmt.Errorf("publish event %s error: %w", event.Subject(), err))
	}
	return nil
}

func (b *NATSBus) publishFailure(err error) error {
	if !b.Healthy() {
		return fmt.Errorf("%w: %w", ErrBrokerUnavailable, err)
	}
	return err
}

func (b *NATSBus) Consume(ctx context.Context, processor *Processor, sub Subscription) {
	b.runConsumer(ctx, processor, sub, func(bool) {})
}

func (b *NATSBus) runConsumer(ctx context.Context, processor *Processor, sub Subscription, ready func(bool)) {
	for ctx.Err() == nil {
		if err := b.consume(ctx, processor, sub, ready); err != nil && ctx.Err() == nil {
			slog.Warn("event_consumer_interrupted", slog.String("consumer", sub.Consumer), slog.String("error", err.Error()))
		}
		wait(ctx, consumerRetryWait)
	}
}

func (b *NATSBus) consume(ctx context.Context, processor *Processor, sub Subscription, ready func(bool)) error {
	setupCtx, cancel := context.WithTimeout(ctx, natsSetupTimeout)
	defer cancel()
	b.forgetStream(sub.Source)
	if err := b.ensureStream(setupCtx, sub.Source); err != nil {
		return err
	}
	subjects := make([]string, 0, len(sub.Names))
	for _, name := range sub.Names {
		subjects = append(subjects, subject(sub.Source, name))
	}
	consumer, err := b.js.CreateOrUpdateConsumer(setupCtx, streamName(sub.Source), jetstream.ConsumerConfig{
		Durable:        sub.Consumer,
		FilterSubjects: subjects,
		AckPolicy:      jetstream.AckExplicitPolicy,
		AckWait:        consumerAckWait,
		MaxDeliver:     -1,
	})
	if err != nil {
		return fmt.Errorf("create consumer %s error: %w", sub.Consumer, err)
	}

	consumption, err := consumer.Consume(
		func(msg jetstream.Msg) { deliver(ctx, processor, sub, msg) },
		jetstream.PullMaxMessages(1),
		jetstream.PullHeartbeat(2*time.Second),
		jetstream.ConsumeErrHandler(func(consumption jetstream.ConsumeContext, err error) {
			slog.Warn("event_consumer_error", slog.String("consumer", sub.Consumer), slog.String("error", err.Error()))
			if errors.Is(err, jetstream.ErrNoHeartbeat) || errors.Is(err, nats.ErrNoResponders) || errors.Is(err, jetstream.ErrConsumerDeleted) || errors.Is(err, jetstream.ErrBadRequest) {
				consumption.Stop()
			}
		}),
	)
	if err != nil {
		return fmt.Errorf("start consumer %s error: %w", sub.Consumer, err)
	}
	ready(true)
	defer ready(false)
	select {
	case <-ctx.Done():
		consumption.Stop()
		<-consumption.Closed()
		return nil
	case <-consumption.Closed():
		return fmt.Errorf("consumer %s closed", sub.Consumer)
	}
}

func deliver(ctx context.Context, processor *Processor, sub Subscription, msg jetstream.Msg) {
	attempt := 1
	if metadata, err := msg.Metadata(); err == nil {
		attempt = MaxAttempts
		if metadata.NumDelivered < MaxAttempts {
			attempt = int(metadata.NumDelivered)
		}
	}
	var event Event
	if err := json.Unmarshal(msg.Data(), &event); err != nil {
		slog.Error("event_envelope_invalid", slog.String("subject", msg.Subject()), slog.String("error", err.Error()))
		_ = msg.TermWithReason("invalid envelope")
		return
	}
	if err := processor.Process(ctx, sub, event, attempt); err != nil {
		_ = msg.NakWithDelay(retryBackoff(attempt))
		return
	}
	if err := msg.Ack(); err != nil {
		slog.Warn("event_ack_failed", slog.String("consumer", sub.Consumer), slog.String("error", err.Error()))
	}
}

func (b *NATSBus) ensureStream(ctx context.Context, source string) error {
	b.mu.Lock()
	ready := b.streams[source]
	b.mu.Unlock()
	if ready {
		return nil
	}
	retention := defaultRetention
	if source == "identity" {
		retention = identityRetention
	}
	if _, err := b.js.CreateOrUpdateStream(ctx, jetstream.StreamConfig{
		Name:     streamName(source),
		Subjects: []string{"bridgecare." + source + ".>"},
		Storage:  jetstream.FileStorage,
		MaxAge:   retention,
	}); err != nil {
		return fmt.Errorf("ensure stream %s error: %w", streamName(source), err)
	}
	b.mu.Lock()
	b.streams[source] = true
	b.mu.Unlock()
	return nil
}

func (b *NATSBus) forgetStream(source string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.streams, source)
}

func streamName(source string) string {
	return "BRIDGECARE_" + strings.ToUpper(source)
}
