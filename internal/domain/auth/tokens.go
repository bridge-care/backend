package auth

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	goredis "github.com/redis/go-redis/v9"

	"github.com/bridge-care/backend/internal/platform/middleware"
)

const (
	revokedJTIPrefix  = "revoked:jti:"
	revokedUserPrefix = "revoked:user:"
)

func (s *Service) IsTokenRevoked(ctx context.Context, jti string) (bool, error) {
	if strings.TrimSpace(jti) == "" {
		return false, nil
	}
	if s.redis == nil {
		return false, nil
	}
	exists, err := s.redis.Exists(ctx, revokedJTIPrefix+jti).Result()
	if err != nil {
		return false, fmt.Errorf("check token revocation error: %w", err)
	}
	return exists > 0, nil
}

func (s *Service) IsUserTokenRevoked(ctx context.Context, userID string, issuedAt time.Time) (bool, error) {
	if strings.TrimSpace(userID) == "" || s.redis == nil {
		return false, nil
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

func (s *Service) RevokeUserTokensBefore(ctx context.Context, userID string, ttl time.Duration) error {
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

func (s *Service) ConsumeRefreshJTI(ctx context.Context, jti string, expiresAt *jwt.NumericDate) (bool, error) {
	if strings.TrimSpace(jti) == "" {
		return false, ErrInvalidToken
	}
	if s.redis == nil {
		return true, nil
	}
	ttl := 24 * time.Hour
	if expiresAt != nil {
		remaining := time.Until(expiresAt.Time)
		if remaining <= 0 {
			return false, ErrInvalidToken
		}
		ttl = remaining
	}
	consumed, err := s.redis.SetNX(ctx, revokedJTIPrefix+jti, "1", ttl).Result()
	if err != nil {
		return false, fmt.Errorf("consume refresh jti error: %w", err)
	}
	return consumed, nil
}

func (s *Service) revokeTokenJTI(ctx context.Context, jti string, expiresAt *jwt.NumericDate) error {
	if strings.TrimSpace(jti) == "" || s.redis == nil {
		return nil
	}
	ttl := 24 * time.Hour
	if expiresAt != nil {
		remaining := time.Until(expiresAt.Time)
		if remaining <= 0 {
			return nil
		}
		ttl = remaining
	}
	if err := s.redis.Set(ctx, revokedJTIPrefix+jti, "1", ttl).Err(); err != nil {
		return fmt.Errorf("store revoked jti error: %w", err)
	}
	return nil
}

func (s *Service) generateAccessToken(user *User) (string, int, error) {
	expiresIn := s.config.JWTExpiryMinutes * 60
	expiresAt := time.Now().Add(time.Duration(s.config.JWTExpiryMinutes) * time.Minute)
	tokenStr, err := signUserJWT(user, "access", s.config.JWTSecret, expiresAt)
	if err != nil {
		return "", 0, err
	}
	return tokenStr, expiresIn, nil
}

func (s *Service) generateRefreshToken(user *User) (string, error) {
	expiresAt := time.Now().Add(time.Duration(s.config.RefreshTokenExpiryDays) * 24 * time.Hour)
	return signUserJWT(user, "refresh", s.config.JWTRefreshSecret, expiresAt)
}

func signUserJWT(user *User, tokenType string, secret string, expiresAt time.Time) (string, error) {
	var providerIDStr *string
	if user.ProviderID != nil {
		val := user.ProviderID.String()
		providerIDStr = &val
	}

	now := time.Now().UTC()
	claims := &middleware.UserClaims{
		UserID:     user.ID.String(),
		ProviderID: providerIDStr,
		Email:      user.Email,
		Role:       user.Role,
		IsVerified: user.IsVerified,
		TokenType:  tokenType,
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        uuid.NewString(),
			ExpiresAt: jwt.NewNumericDate(expiresAt),
			IssuedAt:  jwt.NewNumericDate(now),
			Subject:   user.ID.String(),
		},
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	tokenStr, err := token.SignedString([]byte(secret))
	if err != nil {
		return "", fmt.Errorf("sign %s token error: %w", tokenType, err)
	}
	return tokenStr, nil
}

func parseJWTWithSecret(tokenStr string, secret string, expectedType string) (*middleware.UserClaims, error) {
	claims := &middleware.UserClaims{}
	token, err := jwt.ParseWithClaims(tokenStr, claims, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", t.Header["alg"])
		}
		return []byte(secret), nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}))
	if err != nil || !token.Valid {
		return nil, ErrInvalidToken
	}
	if expectedType != "" && claims.TokenType != expectedType {
		return nil, ErrInvalidToken
	}
	if strings.TrimSpace(claims.ID) == "" {
		return nil, ErrInvalidToken
	}
	return claims, nil
}
