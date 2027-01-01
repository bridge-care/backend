package auth

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/bridge-care/backend/internal/platform/sessionstate"
	"github.com/bridge-care/backend/internal/platform/token"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

func (s *Service) IsTokenRevoked(ctx context.Context, jti string) (bool, error) {
	return sessionstate.New(s.redis).IsTokenRevoked(ctx, jti)
}

func (s *Service) IsUserTokenRevoked(ctx context.Context, userID string, issuedAt time.Time) (bool, error) {
	return sessionstate.New(s.redis).IsUserTokenRevoked(ctx, userID, issuedAt)
}

func (s *Service) RevokeUserTokensBefore(ctx context.Context, userID string, ttl time.Duration) error {
	return sessionstate.New(s.redis).RevokeUserTokensBefore(ctx, userID, ttl)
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
	consumed, err := s.redis.SetNX(ctx, sessionstate.RevokedJTIPrefix+jti, "1", ttl).Result()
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
	if err := s.redis.Set(ctx, sessionstate.RevokedJTIPrefix+jti, "1", ttl).Err(); err != nil {
		return fmt.Errorf("store revoked jti error: %w", err)
	}
	return nil
}

func (s *Service) generateAccessToken(user *User) (string, int, error) {
	expiresIn := s.config.JWTExpiryMinutes * 60
	expiresAt := time.Now().Add(time.Duration(s.config.JWTExpiryMinutes) * time.Minute)
	tokenStr, err := s.signUserJWT(user, token.Access, expiresAt)
	if err != nil {
		return "", 0, err
	}
	return tokenStr, expiresIn, nil
}

func (s *Service) generateRefreshToken(user *User) (string, error) {
	expiresAt := time.Now().Add(time.Duration(s.config.RefreshTokenExpiryDays) * 24 * time.Hour)
	return s.signUserJWT(user, token.Refresh, expiresAt)
}

func (s *Service) signUserJWT(user *User, tokenType string, expiresAt time.Time) (string, error) {
	var providerIDStr *string
	if user.ProviderID != nil {
		val := user.ProviderID.String()
		providerIDStr = &val
	}

	now := time.Now().UTC()
	claims := token.Claims{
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

	tokenStr, err := s.signer.Sign(claims)
	if err != nil {
		return "", fmt.Errorf("sign %s token error: %w", tokenType, err)
	}
	return tokenStr, nil
}
