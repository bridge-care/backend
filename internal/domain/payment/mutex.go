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

var deleteOwnedSlotLocksScript = redis.NewScript(`
local deleted = 0
for i = 1, #KEYS do
	if redis.call("GET", KEYS[i]) == ARGV[1] then
		deleted = deleted + redis.call("DEL", KEYS[i])
	end
end
return deleted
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

func (s *Service) releaseOwnedBookingSlotLocks(ctx context.Context, providerID uuid.UUID, bookingID uuid.UUID, start time.Time, end time.Time) {
	if s.redis == nil {
		return
	}
	var keys []string
	for cur := start.UTC(); cur.Before(end.UTC()); cur = cur.Add(time.Hour) {
		keys = append(keys, fmt.Sprintf("lock:slot:%s:%d", providerID, cur.Unix()))
	}
	if len(keys) > 0 {
		_ = deleteOwnedSlotLocksScript.Run(ctx, s.redis, keys, bookingID.String()).Err()
	}
}
