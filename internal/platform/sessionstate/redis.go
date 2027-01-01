package sessionstate

import (
	"context"
	"fmt"
	goredis "github.com/redis/go-redis/v9"
	"strconv"
	"strings"
	"time"
)

type Checker struct{ redis *goredis.Client }

func New(client *goredis.Client) Checker { return Checker{redis: client} }

const (
	RevokedJTIPrefix   = "revoked:jti:"
	revokedUserPrefix  = "revoked:user:"
	InactiveUserPrefix = "inactive:user:"
)

func (s Checker) IsTokenRevoked(ctx context.Context, jti string) (bool, error) {
	if strings.TrimSpace(jti) == "" {
		return false, nil
	}
	if s.redis == nil {
		return false, nil
	}
	exists, err := s.redis.Exists(ctx, RevokedJTIPrefix+jti).Result()
	if err != nil {
		return false, fmt.Errorf("check token revocation error: %w", err)
	}
	return exists > 0, nil
}

func (s Checker) IsUserTokenRevoked(ctx context.Context, userID string, issuedAt time.Time) (bool, error) {
	if strings.TrimSpace(userID) == "" || s.redis == nil {
		return false, nil
	}
	inactive, err := s.redis.Exists(ctx, InactiveUserPrefix+userID).Result()
	if err != nil {
		return false, fmt.Errorf("check inactive user: %w", err)
	}
	if inactive != 0 {
		return true, nil
	}
	raw, err := s.redis.Get(ctx, revokedUserPrefix+userID).Result()
	if err != nil {
		if err == goredis.Nil {
			return false, nil
		}
		return false, fmt.Errorf("check user revocation error: %w", err)
	}
	revokedAtNano, parseErr := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if parseErr != nil {
		return true, nil
	}
	return issuedAt.IsZero() || issuedAt.UTC().UnixNano() <= revokedAtNano, nil
}

func (s Checker) RevokeUserTokensBefore(ctx context.Context, userID string, ttl time.Duration) error {
	if strings.TrimSpace(userID) == "" || s.redis == nil {
		return nil
	}
	if ttl <= 0 {
		ttl = 7 * 24 * time.Hour
	}
	nowNano := strconv.FormatInt(time.Now().UTC().UnixNano(), 10)
	if err := s.redis.Set(ctx, revokedUserPrefix+userID, nowNano, ttl).Err(); err != nil {
		return fmt.Errorf("store user token revocation error: %w", err)
	}
	return nil
}
