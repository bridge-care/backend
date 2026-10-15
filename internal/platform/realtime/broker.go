package realtime

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

type EventEnvelope struct {
	SenderID uuid.UUID       `json:"sender_id"`
	Event    string          `json:"event"`
	Payload  json.RawMessage `json:"payload"`
}

type Broker interface {
	Publish(ctx context.Context, channel string, senderID uuid.UUID, event string, payload any) error
	Subscribe(ctx context.Context, channel string) *redis.PubSub
}

type redisBroker struct {
	client *redis.Client
}

func NewBroker(client *redis.Client) Broker {
	return &redisBroker{client: client}
}

func (b *redisBroker) Publish(ctx context.Context, channel string, senderID uuid.UUID, event string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal payload error: %w", err)
	}

	envelope := EventEnvelope{
		SenderID: senderID,
		Event:    event,
		Payload:  raw,
	}

	bytes, err := json.Marshal(envelope)
	if err != nil {
		return fmt.Errorf("marshal envelope error: %w", err)
	}

	return b.client.Publish(ctx, channel, bytes).Err()
}

func (b *redisBroker) Subscribe(ctx context.Context, channel string) *redis.PubSub {
	return b.client.Subscribe(ctx, channel)
}
