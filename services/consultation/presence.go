package consultation

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const presenceHeartbeat = 5 * time.Second
const presenceTTL = 15 * time.Second

var renewPresence = redis.NewScript(`
local t = redis.call('TIME')
local now = t[1] * 1000 + math.floor(t[2] / 1000)
for _, key in ipairs(KEYS) do
    redis.call('ZREMRANGEBYSCORE', key, '-inf', now)
end
redis.call('ZADD', KEYS[1], now + ARGV[2], ARGV[1])
redis.call('PEXPIRE', KEYS[1], ARGV[2])
return redis.call('ZCARD', KEYS[2]) > 0 and 1 or 0
`)

func presenceKeys(id uuid.UUID, role string) []string {
	prefix := "consultation:presence:{" + id.String() + "}:"
	if role == "DOCTOR" {
		return []string{prefix + "doctor", prefix + "patient"}
	}
	return []string{prefix + "patient", prefix + "doctor"}
}

func (h *Hub) trackPresence(ctx context.Context, client *Client) {
	if h.service.redis == nil || (client.Role != "PATIENT" && client.Role != "DOCTOR") {
		return
	}
	cache := h.service.redis
	keys := presenceKeys(client.ConsultationID, client.Role)
	member := uuid.NewString()
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		_ = cache.ZRem(cleanup, keys[0], member).Err()
	}()
	ticker := time.NewTicker(h.presenceHeartbeat)
	defer ticker.Stop()
	engaged := false
	for ctx.Err() == nil {
		both, err := renewPresence.Run(ctx, cache, keys, member, h.presenceTTL.Milliseconds()).Int()
		if err == nil && both == 1 && !engaged && ctx.Err() == nil {
			activation, cancel := context.WithTimeout(ctx, 5*time.Second)
			engaged = h.service.EngageSession(activation, client.ConsultationID) == nil
			cancel()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
