package sessionstate

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/bridge-care/backend/internal/platform/token"
	goredis "github.com/redis/go-redis/v9"
)

type Session struct {
	UserID    string    `json:"user_id"`
	TokenID   string    `json:"token_id"`
	SessionID string    `json:"session_id,omitempty"`
	IssuedAt  time.Time `json:"issued_at"`
}

func FromClaims(claims *token.Claims) Session {
	session := Session{UserID: claims.UserID, TokenID: claims.ID, SessionID: claims.SessionID}
	if session.SessionID == "" {
		session.SessionID = claims.ID
	}
	if claims.IssuedAt != nil {
		session.IssuedAt = claims.IssuedAt.Time
	}
	return session
}

type Checker struct{ redis *goredis.Client }

func New(client *goredis.Client) Checker { return Checker{redis: client} }

const (
	RevokedJTIPrefix     = "revoked:jti:"
	revokedUserPrefix    = "revoked:user:"
	InactiveUserPrefix   = "inactive:user:"
	revokedSessionPrefix = "revoked:session:"
	defaultRevocationTTL = 7 * 24 * time.Hour
)

func (s Checker) IsSessionRevoked(ctx context.Context, session Session) (bool, error) {
	keys := session.revocationKeys()
	if s.redis == nil || len(keys) == 0 {
		return false, nil
	}
	pipe := s.redis.Pipeline()
	blocked := pipe.Exists(ctx, keys...)
	var revokedBefore *goredis.StringCmd
	if strings.TrimSpace(session.UserID) != "" {
		revokedBefore = pipe.Get(ctx, revokedUserPrefix+session.UserID)
	}
	if _, err := pipe.Exec(ctx); err != nil && !errors.Is(err, goredis.Nil) {
		return false, fmt.Errorf("check session revocation: %w", err)
	}
	if blocked.Val() > 0 {
		return true, nil
	}
	if revokedBefore == nil || errors.Is(revokedBefore.Err(), goredis.Nil) {
		return false, nil
	}
	revokedAtNano, err := strconv.ParseInt(strings.TrimSpace(revokedBefore.Val()), 10, 64)
	return err != nil || session.IssuedAt.IsZero() || session.IssuedAt.UnixNano() <= revokedAtNano, nil
}

func (s Session) revocationKeys() []string {
	keys := make([]string, 0, 3)
	if strings.TrimSpace(s.SessionID) != "" {
		keys = append(keys, revokedSessionPrefix+s.SessionID)
	}
	if strings.TrimSpace(s.TokenID) != "" {
		keys = append(keys, RevokedJTIPrefix+s.TokenID)
	}
	if strings.TrimSpace(s.UserID) != "" {
		keys = append(keys, InactiveUserPrefix+s.UserID)
	}
	return keys
}

func (s Checker) RevokeSession(ctx context.Context, sessionID string, ttl time.Duration) error {
	if strings.TrimSpace(sessionID) == "" || s.redis == nil {
		return nil
	}
	if ttl <= 0 {
		ttl = defaultRevocationTTL
	}
	if err := s.redis.Set(ctx, revokedSessionPrefix+sessionID, "1", ttl).Err(); err != nil {
		return fmt.Errorf("store session revocation: %w", err)
	}
	return nil
}

func (s Checker) RevokeUserTokensBefore(ctx context.Context, userID string, ttl time.Duration) error {
	if strings.TrimSpace(userID) == "" || s.redis == nil {
		return nil
	}
	if ttl <= 0 {
		ttl = defaultRevocationTTL
	}
	nowNano := strconv.FormatInt(time.Now().UTC().UnixNano(), 10)
	if err := s.redis.Set(ctx, revokedUserPrefix+userID, nowNano, ttl).Err(); err != nil {
		return fmt.Errorf("store user token revocation error: %w", err)
	}
	return nil
}
