package auth_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/sessionstate"
	"github.com/bridge-care/backend/internal/platform/token"
	"github.com/bridge-care/backend/internal/platform/token/tokentest"
	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/services/identity/auth"
)

const sessionTestTTL = 7 * 24 * time.Hour

func TestLegacyRefreshLogoutRevokesRotation(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	signer, verifier := tokentest.New(t)
	svc := auth.NewService(auth.NewRepository(env.PGPool), &config.Config{JWTExpiryMinutes: 15, RefreshTokenExpiryDays: 7}, env.RedisClient, signer)
	userID := registerSessionTestUser(t, svc)
	for _, withAccess := range []bool{false, true} {
		name := "refresh_only"
		if withAccess {
			name = "access_and_refresh"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			refresh := newLegacySessionClaims(userID, token.Refresh, sessionTestTTL)
			oldRefresh := tokentest.Sign(t, signer, refresh)
			rotated, newRefresh, err := svc.RefreshToken(ctx, oldRefresh)
			if err != nil {
				t.Fatal(err)
			}
			var oldAccess string
			access := newLegacySessionClaims(userID, token.Access, time.Minute)
			if withAccess {
				oldAccess = tokentest.Sign(t, signer, access)
			}
			if err := svc.Logout(ctx, oldAccess, oldRefresh); err != nil {
				t.Fatal(err)
			}
			if withAccess {
				assertSessionRevocationTTL(t, env.RedisClient, access.ID)
			}
			assertSessionRevocationTTL(t, env.RedisClient, refresh.ID)
			checkSessionAccess(t, svc, verifier, rotated.AccessToken, http.StatusUnauthorized)
			if _, _, err := svc.RefreshToken(ctx, newRefresh); !errors.Is(err, auth.ErrInvalidToken) {
				t.Errorf("rotated refresh after logout: got %v, want ErrInvalidToken", err)
			}
		})
	}
}

func TestRefreshRejectsUserRevokedAfterInitialCheck(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	signer, _ := tokentest.New(t)
	client := redis.NewClient(env.RedisClient.Options())
	t.Cleanup(func() { _ = client.Close() })
	svc := auth.NewService(auth.NewRepository(env.PGPool), &config.Config{JWTExpiryMinutes: 15, RefreshTokenExpiryDays: 7}, client, signer)
	userID := registerSessionTestUser(t, svc)
	claims := newLegacySessionClaims(userID, token.Refresh, sessionTestTTL)
	claims.SessionID = uuid.NewString()
	hook := &refreshConsumptionHook{key: sessionstate.RevokedJTIPrefix + claims.ID, revoke: func(ctx context.Context) error {
		return sessionstate.New(env.RedisClient).RevokeUserTokensBefore(ctx, userID, sessionTestTTL)
	}}
	client.AddHook(hook)
	resp, refresh, err := svc.RefreshToken(t.Context(), tokentest.Sign(t, signer, claims))
	if !hook.revoked {
		t.Fatal("user revocation did not occur after refresh consumption")
	}
	if !errors.Is(err, auth.ErrInvalidToken) || resp != nil || refresh != "" {
		t.Errorf("refresh returned tokens after user revocation: access=%t refresh=%t err=%v", resp != nil, refresh != "", err)
	}
}

func registerSessionTestUser(t *testing.T, svc *auth.Service) string {
	t.Helper()
	user, err := svc.RegisterPatient(t.Context(), &auth.RegisterPatientRequest{
		Email: "legacy.session@bridgecare.id", Password: "Password123!", FullName: "Legacy Session", PhoneNumber: "+628123450003",
	})
	if err != nil {
		t.Fatal(err)
	}
	return user.UserID.String()
}

func newLegacySessionClaims(userID, tokenType string, ttl time.Duration) token.Claims {
	now := time.Now()
	return token.Claims{UserID: userID, Role: "PATIENT", TokenType: tokenType, RegisteredClaims: jwt.RegisteredClaims{
		ID: uuid.NewString(), Subject: userID, IssuedAt: jwt.NewNumericDate(now.Add(-time.Minute)), ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
	}}
}

func assertSessionRevocationTTL(t *testing.T, client *redis.Client, id string) {
	t.Helper()
	if ttl, err := client.PTTL(t.Context(), "revoked:session:"+id).Result(); err != nil || ttl < sessionTestTTL-time.Minute || ttl > sessionTestTTL {
		t.Errorf("revoked session TTL = %v, want %v: %v", ttl, sessionTestTTL, err)
	}
}

type refreshConsumptionHook struct {
	key     string
	revoke  func(context.Context) error
	revoked bool
}

func (*refreshConsumptionHook) DialHook(next redis.DialHook) redis.DialHook { return next }

func (*refreshConsumptionHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

func (h *refreshConsumptionHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		if err := next(ctx, cmd); err != nil {
			return err
		}
		if cmd.Name() == "set" && cmd.Args()[1] == h.key {
			if err := h.revoke(ctx); err != nil {
				return err
			}
			h.revoked = true
		}
		return nil
	}
}
