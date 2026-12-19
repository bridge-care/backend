package realtime_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/realtime"
	"github.com/bridge-care/backend/internal/testutil"
)

func TestRedisBrokerPublishSubscribe(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	broker := realtime.NewBroker(env.RedisClient)
	channel := "test:channel:" + uuid.NewString()
	sub := broker.Subscribe(ctx, channel)
	defer func() { _ = sub.Close() }()

	if _, err := sub.Receive(ctx); err != nil {
		t.Fatalf("subscribe receive error: %v", err)
	}

	sender := uuid.New()
	if err := broker.Publish(ctx, channel, sender, "PING", map[string]string{"ok": "yes"}); err != nil {
		t.Fatalf("publish error: %v", err)
	}

	select {
	case msg := <-sub.Channel():
		if msg == nil || len(msg.Payload) == 0 {
			t.Fatalf("expected non-empty pubsub payload")
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for pubsub message")
	}
}
