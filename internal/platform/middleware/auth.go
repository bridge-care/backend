package middleware

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/bridge-care/backend/internal/platform/response"
)

type contextKey string

const UserContextKey contextKey = "auth_user_claims"

type TokenRevocationChecker interface {
	IsTokenRevoked(ctx context.Context, jti string) (bool, error)
	IsUserTokenRevoked(ctx context.Context, userID string, issuedAt time.Time) (bool, error)
}

type UserClaims struct {
	UserID     string  `json:"user_id"`
	ProviderID *string `json:"provider_id,omitempty"`
	Email      string  `json:"email"`
	Role       string  `json:"role"`
	IsVerified bool    `json:"is_verified"`
	TokenType  string  `json:"token_type,omitempty"`
	jwt.RegisteredClaims
}

func Authenticate(jwtSecret string, revokers ...TokenRevocationChecker) func(http.Handler) http.Handler {
	var revoker TokenRevocationChecker
	if len(revokers) > 0 {
		revoker = revokers[0]
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tokenStr, code, msg := extractBearerToken(r.Header.Get("Authorization"))
			if code != "" {
				response.Error(w, http.StatusUnauthorized, code, msg, nil)
				return
			}

			claims, code, msg := validateAccessToken(r.Context(), tokenStr, jwtSecret, revoker)
			if code != "" {
				response.Error(w, http.StatusUnauthorized, code, msg, nil)
				return
			}

			ctx := context.WithValue(r.Context(), UserContextKey, claims)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func extractBearerToken(authHeader string) (string, string, string) {
	if authHeader == "" {
		return "", "UNAUTHORIZED", "Missing authorization header"
	}
	parts := strings.SplitN(authHeader, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "bearer") || strings.TrimSpace(parts[1]) == "" {
		return "", "INVALID_TOKEN", "Invalid authorization header format"
	}
	return strings.TrimSpace(parts[1]), "", ""
}

func validateAccessToken(ctx context.Context, tokenStr string, jwtSecret string, revoker TokenRevocationChecker) (*UserClaims, string, string) {
	claims := &UserClaims{}
	token, err := jwt.ParseWithClaims(tokenStr, claims, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", t.Header["alg"])
		}
		return []byte(jwtSecret), nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}))
	if err != nil || !token.Valid {
		return nil, "INVALID_TOKEN", "Token is invalid or expired"
	}
	if claims.TokenType != "access" {
		return nil, "INVALID_TOKEN", "Invalid access token type"
	}
	if strings.TrimSpace(claims.ID) == "" {
		return nil, "INVALID_TOKEN", "Missing access token identifier"
	}
	if revoker != nil {
		revoked, checkErr := revoker.IsTokenRevoked(ctx, claims.ID)
		if checkErr != nil || revoked {
			return nil, "TOKEN_REVOKED", "Token has been revoked"
		}
		var issuedAt time.Time
		if claims.IssuedAt != nil {
			issuedAt = claims.IssuedAt.Time
		}
		userRevoked, userErr := revoker.IsUserTokenRevoked(ctx, claims.UserID, issuedAt)
		if userErr != nil || userRevoked {
			return nil, "TOKEN_REVOKED", "Session has been revoked"
		}
	}
	return claims, "", ""
}

func RequireRole(allowedRoles ...string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			claims, ok := GetUserClaims(r.Context())
			if !ok {
				response.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "User claims not found in context", nil)
				return
			}

			for _, role := range allowedRoles {
				if claims.Role == role {
					next.ServeHTTP(w, r)
					return
				}
			}

			response.Error(w, http.StatusForbidden, "FORBIDDEN", "Access denied for this role", nil)
		})
	}
}

func GetUserClaims(ctx context.Context) (*UserClaims, bool) {
	claims, ok := ctx.Value(UserContextKey).(*UserClaims)
	return claims, ok
}
