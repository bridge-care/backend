package auth_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/platform/sessionstate"
	"github.com/bridge-care/backend/internal/platform/token"
	"github.com/bridge-care/backend/internal/platform/token/tokentest"
	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/services/identity/auth"
)

func newTestAuthService(t *testing.T, env *testutil.TestEnv) (*auth.Service, token.Verifier) {
	t.Helper()
	signer, verifier := tokentest.New(t)
	cfg := &config.Config{
		AppEnv:                 "test",
		JWTExpiryMinutes:       15,
		RefreshTokenExpiryDays: 7,
	}
	repo := auth.NewRepository(env.PGPool)
	svc := auth.NewService(repo, cfg, env.RedisClient, signer)
	svc.SetAuditLogger(audit.NewAuditService(env.PGPool, "identity"))
	return svc, verifier
}

func parseClaimsForTest(t *testing.T, raw string, verifier token.Verifier) *token.Claims {
	t.Helper()
	claims, err := verifier.Verify(context.Background(), raw, token.Access)
	if err != nil {
		t.Fatalf("parse jwt error: %v", err)
	}
	return claims
}

func TestRegisterPatientAndLoginClaims(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	svc, verifier := newTestAuthService(t, env)
	ctx := context.Background()

	regReq := &auth.RegisterPatientRequest{
		Email:       "sarah.patient@bridgecare.id",
		Password:    "Password123!",
		FullName:    "Sarah Santoso",
		PhoneNumber: "+6281122334455",
	}
	regResp, err := svc.RegisterPatient(ctx, regReq)
	if err != nil || regResp.Role != "PATIENT" || regResp.ProviderID != nil {
		t.Fatalf("unexpected register patient result resp=%+v err=%v", regResp, err)
	}
	if _, err := svc.RegisterPatient(ctx, regReq); !errors.Is(err, auth.ErrUserAlreadyExists) {
		t.Fatalf("expected ErrUserAlreadyExists, got %v", err)
	}

	loginResp, refreshToken, err := svc.Login(ctx, &auth.LoginRequest{Email: regReq.Email, Password: regReq.Password})
	if err != nil || loginResp.AccessToken == "" || refreshToken == "" {
		t.Fatalf("unexpected login error: %v", err)
	}
	claims := parseClaimsForTest(t, loginResp.AccessToken, verifier)
	if claims.TokenType != "access" || claims.ID == "" || claims.ProviderID != nil {
		t.Fatalf("unexpected access claims: %+v", claims)
	}
	if _, _, err := svc.Login(ctx, &auth.LoginRequest{Email: regReq.Email, Password: "WrongPassword!"}); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("expected ErrInvalidCredentials, got %v", err)
	}
}

func TestRegisterProviderRejectsAdmin(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	svc, _ := newTestAuthService(t, env)
	ctx := context.Background()

	_, err := svc.RegisterProvider(ctx, &auth.RegisterProviderRequest{
		Email: "fake.admin@bridgecare.id", Password: "Password123!", FullName: "Fake Admin", PhoneNumber: "+62811000999",
		Role: "ADMIN", STRNumber: "STR-ADM-1", SIPNumber: "SIP-ADM-1", Specialization: "Admin", HourlyRate: decimal.NewFromInt(150000),
	})
	if !errors.Is(err, auth.ErrAdminRegistrationForbidden) {
		t.Fatalf("expected ErrAdminRegistrationForbidden, got %v", err)
	}
}

func TestRegisterProviderAtomicAndClaims(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	svc, verifier := newTestAuthService(t, env)
	ctx := context.Background()

	provReq := &auth.RegisterProviderRequest{
		Email: "nurse.maya@bridgecare.id", Password: "Password123!", FullName: "Ns. Maya Putri", PhoneNumber: "+628123450001",
		Role: "NURSE", STRNumber: "STR-NURSE-7788", SIPNumber: "SIP-NURSE-7788", Specialization: "Perawat Medis", HourlyRate: decimal.NewFromInt(185000),
	}
	fraction := *provReq
	fraction.Email = "fractional.nurse@bridgecare.id"
	fraction.PhoneNumber = "+628123450002"
	fraction.STRNumber = "STR-NURSE-FRACTION"
	fraction.SIPNumber = "SIP-NURSE-FRACTION"
	fraction.HourlyRate = decimal.RequireFromString("185000.25")
	if _, err := svc.RegisterProvider(ctx, &fraction); !errors.Is(err, auth.ErrValidation) {
		t.Errorf("fractional registration rate must fail validation: %v", err)
	}

	regResp, err := svc.RegisterProvider(ctx, provReq)
	if err != nil || regResp.ProviderID == nil || *regResp.ProviderID == uuid.Nil {
		t.Fatalf("unexpected provider register resp=%+v err=%v", regResp, err)
	}

	if _, err := svc.UpdateProfile(ctx, &middleware.UserClaims{UserID: regResp.UserID.String(), Role: "NURSE"}, &auth.UpdateProfileRequest{HourlyRate: &fraction.HourlyRate}); !errors.Is(err, auth.ErrValidation) {
		t.Errorf("fractional profile rate must fail validation: %v", err)
	}

	loginResp, _, err := svc.Login(ctx, &auth.LoginRequest{Email: provReq.Email, Password: provReq.Password})
	if err != nil || loginResp.User.ProviderID == nil || *loginResp.User.ProviderID != *regResp.ProviderID {
		t.Fatalf("expected login user.provider_id=%s err=%v", regResp.ProviderID, err)
	}

	claims := parseClaimsForTest(t, loginResp.AccessToken, verifier)
	if claims.ProviderID == nil || *claims.ProviderID != regResp.ProviderID.String() || claims.IsVerified {
		t.Fatalf("expected provider_id=%s is_verified=false, got %+v", regResp.ProviderID, claims)
	}
}

func TestLegacyTokensGainSessionOnRefresh(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	signer, verifier := tokentest.New(t)
	cfg := &config.Config{JWTExpiryMinutes: 15, RefreshTokenExpiryDays: 7}
	svc := auth.NewService(auth.NewRepository(env.PGPool), cfg, env.RedisClient, signer)
	ctx := t.Context()
	user, err := svc.RegisterPatient(ctx, &auth.RegisterPatientRequest{
		Email: "legacy.session@bridgecare.id", Password: "Password123!", FullName: "Legacy User", PhoneNumber: "+628123450002",
	})
	if err != nil {
		t.Fatal(err)
	}
	claims := token.Claims{UserID: user.UserID.String()}
	checkSessionAccess(t, svc, verifier, tokentest.Access(t, signer, claims), http.StatusNoContent)
	claims.TokenType = token.Refresh
	claims.ID = uuid.NewString()
	claims.IssuedAt = jwt.NewNumericDate(time.Now())
	claims.ExpiresAt = jwt.NewNumericDate(time.Now().Add(time.Hour))
	resp, refresh, err := svc.RefreshToken(ctx, tokentest.Sign(t, signer, claims))
	if err != nil {
		t.Fatal(err)
	}
	if sid := testSessionID(t, resp.AccessToken); sid == "" || sid != testSessionID(t, refresh) {
		t.Fatal("legacy refresh must assign the same nonempty sid to both tokens")
	}
}

func checkSessionAccess(t *testing.T, svc *auth.Service, verifier token.Verifier, raw string, want int) {
	t.Helper()
	handler := middleware.Authenticate(verifier, svc)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set("Authorization", "Bearer "+raw)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != want {
		t.Errorf("access status = %d, want %d", rec.Code, want)
	}
}

func testSessionID(t *testing.T, raw string) string {
	t.Helper()
	claims := jwt.MapClaims{}
	if _, _, err := jwt.NewParser().ParseUnverified(raw, claims); err != nil {
		t.Fatal(err)
	}
	sid, _ := claims["sid"].(string)
	return sid
}

func TestRefreshRotationAndLogoutRevocation(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	signer, verifier := tokentest.New(t)
	cfg := &config.Config{JWTExpiryMinutes: 15, RefreshTokenExpiryDays: 7}
	svc := auth.NewService(auth.NewRepository(env.PGPool), cfg, env.RedisClient, signer)
	ctx := t.Context()

	_, err := svc.RegisterPatient(ctx, &auth.RegisterPatientRequest{
		Email: "token.user@bridgecare.id", Password: "Password123!", FullName: "Token User", PhoneNumber: "+628123450002",
	})
	if err != nil {
		t.Fatalf("register user error: %v", err)
	}

	loginResp, refresh1, err := svc.Login(ctx, &auth.LoginRequest{Email: "token.user@bridgecare.id", Password: "Password123!"})
	if err != nil {
		t.Fatalf("login error: %v", err)
	}
	otherDevice, otherRefresh, err := svc.Login(ctx, &auth.LoginRequest{Email: "token.user@bridgecare.id", Password: "Password123!"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.RefreshToken(ctx, loginResp.AccessToken); err == nil {
		t.Fatalf("expected refresh to reject access token")
	}

	refreshResp, refresh2, err := svc.RefreshToken(ctx, refresh1)
	if err != nil || refreshResp.AccessToken == "" || refresh2 == refresh1 {
		t.Fatalf("expected rotated refresh token, err=%v", err)
	}
	if _, _, err := svc.RefreshToken(ctx, refresh1); err == nil {
		t.Fatalf("expected old refresh token rejected")
	}
	sid := testSessionID(t, loginResp.AccessToken)
	if sid == "" || sid == testSessionID(t, otherDevice.AccessToken) {
		t.Error("each login must assign a distinct nonempty sid")
	}
	for _, raw := range []string{refresh1, refreshResp.AccessToken, refresh2} {
		if testSessionID(t, raw) != sid {
			t.Error("refresh changed the sid")
		}
	}
	for _, raw := range []string{loginResp.AccessToken, refreshResp.AccessToken, otherDevice.AccessToken} {
		checkSessionAccess(t, svc, verifier, raw, http.StatusNoContent)
	}
	if err := svc.Logout(ctx, loginResp.AccessToken, ""); err != nil {
		t.Fatalf("logout error: %v", err)
	}
	checkSessionAccess(t, svc, verifier, loginResp.AccessToken, http.StatusUnauthorized)
	checkSessionAccess(t, svc, verifier, refreshResp.AccessToken, http.StatusUnauthorized)
	checkSessionAccess(t, svc, verifier, otherDevice.AccessToken, http.StatusNoContent)
	jti := parseClaimsForTest(t, loginResp.AccessToken, verifier).ID
	if exists, err := env.RedisClient.Exists(ctx, sessionstate.RevokedJTIPrefix+jti).Result(); err != nil || exists != 1 {
		t.Errorf("expected access JTI revoked, exists=%d err=%v", exists, err)
	}
	if ttl, err := env.RedisClient.PTTL(ctx, "revoked:session:"+sid).Result(); err != nil || ttl <= 6*24*time.Hour || ttl > 7*24*time.Hour {
		t.Errorf("unexpected session revocation TTL %v: %v", ttl, err)
	}
	if _, _, err := svc.RefreshToken(ctx, refresh2); !errors.Is(err, auth.ErrInvalidToken) {
		t.Errorf("refresh in logged out session: %v", err)
	}
	otherRotated, _, err := svc.RefreshToken(ctx, otherRefresh)
	if err != nil {
		t.Fatalf("refresh in other session: %v", err)
	}
	otherClaims, err := verifier.Verify(ctx, otherRefresh, token.Refresh)
	if err != nil {
		t.Fatal(err)
	}
	otherClaims.ExpiresAt = jwt.NewNumericDate(time.Now().Add(-time.Minute))
	if err := svc.Logout(ctx, otherDevice.AccessToken, tokentest.Sign(t, signer, *otherClaims)); err != nil {
		t.Fatalf("logout with expired refresh: %v", err)
	}
	checkSessionAccess(t, svc, verifier, otherRotated.AccessToken, http.StatusUnauthorized)
}
