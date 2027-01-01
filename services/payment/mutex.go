package payment

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

var releaseTokenMutexScript = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
	return redis.call("DEL", KEYS[1])
end
return 0
`)

func (s *Service) acquireWebhookMutex(ctx context.Context, orderID string) (string, error) {
	if s.redis == nil {
		return "", nil
	}
	mutexKey := "lock:webhook:" + orderID
	token := uuid.NewString()
	deadline := time.Now().Add(2 * time.Second)

	for {
		acquired, err := s.redis.SetNX(ctx, mutexKey, token, 30*time.Second).Result()
		if err != nil {
			return "", fmt.Errorf("acquire webhook mutex error: %w", err)
		}
		if acquired {
			return token, nil
		}
		if time.Now().After(deadline) {
			return "", ErrWebhookLockAcquire
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func (s *Service) releaseWebhookMutex(ctx context.Context, orderID string, token string) {
	if s.redis == nil || token == "" {
		return
	}
	mutexKey := "lock:webhook:" + orderID
	_ = releaseTokenMutexScript.Run(ctx, s.redis, []string{mutexKey}, token).Err()
}
