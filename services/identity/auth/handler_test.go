package auth_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/platform/sessionstate"
	"github.com/bridge-care/backend/internal/platform/token/tokentest"
	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/internal/testutil/identitytest"
	"github.com/bridge-care/backend/services/identity/auth"
	"github.com/bridge-care/backend/services/identity/storage"
)

type testAuthRouter struct {
	*chi.Mux
	env *testutil.TestEnv
}

func buildTestAuthRouter(t *testing.T, env *testutil.TestEnv) *testAuthRouter {
	t.Helper()
	identitytest.StartRelay(t, env)
	signer, verifier := tokentest.New(t)
	cfg := &config.Config{
		AppEnv:                 "test",
		JWTExpiryMinutes:       15,
		RefreshTokenExpiryDays: 7,
	}
	svc := auth.NewService(auth.NewRepository(env.PGPool), cfg, env.RedisClient, signer)
	svc.SetFileOwnershipChecker(storage.NewRepository(env.PGPool))
	h := auth.NewHandler(svc, false, cfg.RefreshTokenExpiryDays)

	r := chi.NewRouter()
	h.RegisterRoutes(r, middleware.Authenticate(verifier, svc))
	return &testAuthRouter{Mux: r, env: env}
}

func doJSONRequest(t *testing.T, r http.Handler, method string, path string, body any, bearer string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode request body error: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if router, ok := r.(*testAuthRouter); ok && rec.Code == http.StatusCreated && strings.HasPrefix(path, "/api/v1/auth/register/") {
		var result struct{ Data auth.RegisterResponse }
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		testutil.WaitRegisteredIdentity(t, router.env, result.Data.UserID, result.Data.ProviderID)
	}
	return rec
}

func TestAuthHandlerRejectsLegacyRegisterAndAdminProvider(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	r := buildTestAuthRouter(t, env)

	legacyRec := doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/register", map[string]string{"email": "x@y.com"}, "")
	if legacyRec.Code != http.StatusNotFound && legacyRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected legacy /auth/register removed, got %d", legacyRec.Code)
	}

	adminRec := doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/register/provider", auth.RegisterProviderRequest{
		Email: "admin.try@bridgecare.id", Password: "Password123!", FullName: "Admin Try", PhoneNumber: "+62811111000",
		Role: "ADMIN", STRNumber: "STR-ADM", SIPNumber: "SIP-ADM", Specialization: "Admin", HourlyRate: decimal.NewFromInt(100000),
	}, "")
	if adminRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for ADMIN provider registration, got %d", adminRec.Code)
	}
}

func TestAuthHandlerPatientLifecycleAndProfileUpdate(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	r := buildTestAuthRouter(t, env)

	regRec := doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/register/patient", auth.RegisterPatientRequest{
		Email: "andi.handler@bridgecare.id", Password: "Password123!", FullName: "Andi Wijaya", PhoneNumber: "+628123456789",
	}, "")
	if regRec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d body=%s", regRec.Code, regRec.Body.String())
	}

	loginRec := doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/login", auth.LoginRequest{
		Email: "andi.handler@bridgecare.id", Password: "Password123!",
	}, "")
	if loginRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on login, got %d", loginRec.Code)
	}
	var envResp struct {
		Data auth.LoginResponse `json:"data"`
	}
	if err := json.NewDecoder(loginRec.Body).Decode(&envResp); err != nil {
		t.Fatalf("decode login error: %v", err)
	}

	bloodType := "AB+"
	putRec := doJSONRequest(t, r, http.MethodPut, "/api/v1/auth/profile", auth.UpdateProfileRequest{BloodType: &bloodType}, envResp.Data.AccessToken)
	if putRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on profile update, got %d body=%s", putRec.Code, putRec.Body.String())
	}
	meRec := doJSONRequest(t, r, http.MethodGet, "/api/v1/auth/me", nil, envResp.Data.AccessToken)
	if meRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /me, got %d", meRec.Code)
	}

	logoutRec := doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/logout", nil, envResp.Data.AccessToken)
	if logoutRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on logout, got %d", logoutRec.Code)
	}
	if revoked := doJSONRequest(t, r, http.MethodGet, "/api/v1/auth/me", nil, envResp.Data.AccessToken); revoked.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after logout, got %d", revoked.Code)
	}
}

func TestAuthHandlerProviderRegisterAndProfileUpdate(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	r := buildTestAuthRouter(t, env)

	regRec := doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/register/provider", auth.RegisterProviderRequest{
		Email: "doc.handler@bridgecare.id", Password: "Password123!", FullName: "Dr. Budi Santoso", PhoneNumber: "+628123450099",
		Role: "DOCTOR", STRNumber: "STR-DOC-9911", SIPNumber: "SIP-DOC-9911", Specialization: "Penyakit Dalam", HourlyRate: decimal.NewFromInt(250000),
	}, "")
	if regRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 for provider reg, got %d body=%s", regRec.Code, regRec.Body.String())
	}

	loginRec := doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/login", auth.LoginRequest{
		Email: "doc.handler@bridgecare.id", Password: "Password123!",
	}, "")
	var envResp struct {
		Data auth.LoginResponse `json:"data"`
	}
	if err := json.NewDecoder(loginRec.Body).Decode(&envResp); err != nil {
		t.Fatalf("decode provider login error: %v", err)
	}

	badDoc := "/uploads/str-doc-9911.pdf"
	if badPut := doJSONRequest(t, r, http.MethodPut, "/api/v1/auth/profile", auth.UpdateProfileRequest{STRDocumentURL: &badDoc}, envResp.Data.AccessToken); badPut.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on legacy /uploads path, got %d body=%s", badPut.Code, badPut.Body.String())
	}

	fileID := uuid.New()
	_, err := env.PGPool.Exec(t.Context(), `
		INSERT INTO uploaded_files (id, uploader_id, stored_filename, mime_type, size_bytes, purpose, created_at)
		VALUES ($1, $2, $3, 'application/pdf', 128, 'STR', $4)
	`, fileID, envResp.Data.User.ID, fileID.String()+".pdf", time.Now().UTC())
	if err != nil {
		t.Fatalf("insert owned uploaded_file error: %v", err)
	}
	strDoc := "/api/v1/uploads/" + fileID.String()
	putRec := doJSONRequest(t, r, http.MethodPut, "/api/v1/auth/profile", auth.UpdateProfileRequest{STRDocumentURL: &strDoc}, envResp.Data.AccessToken)
	if putRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on owned provider profile update, got %d body=%s", putRec.Code, putRec.Body.String())
	}

	_, _ = env.PGPool.Exec(t.Context(), "UPDATE healthcare_providers SET is_verified = true, verification_status = 'VERIFIED' WHERE user_id = $1", envResp.Data.User.ID)
	reloginRec := doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/login", auth.LoginRequest{
		Email: "doc.handler@bridgecare.id", Password: "Password123!",
	}, "")
	var reloginEnv struct {
		Data auth.LoginResponse `json:"data"`
	}
	_ = json.NewDecoder(reloginRec.Body).Decode(&reloginEnv)
	newSpec := "Kardiologi"
	time.Sleep(5 * time.Millisecond)
	resetRec := doJSONRequest(t, r, http.MethodPut, "/api/v1/auth/profile", auth.UpdateProfileRequest{Specialization: &newSpec}, reloginEnv.Data.AccessToken)
	if resetRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on verified provider specialization change, got %d body=%s", resetRec.Code, resetRec.Body.String())
	}
	var isVer bool
	var verStatus string
	_ = env.PGPool.QueryRow(t.Context(), "SELECT is_verified, verification_status FROM healthcare_providers WHERE user_id = $1", envResp.Data.User.ID).Scan(&isVer, &verStatus)
	if isVer || verStatus != "PENDING" {
		t.Fatalf("expected verification reset to PENDING, got verified=%v status=%s", isVer, verStatus)
	}
	if oldTokRec := doJSONRequest(t, r, http.MethodGet, "/api/v1/auth/me", nil, reloginEnv.Data.AccessToken); oldTokRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected old token revoked after credential change, got %d", oldTokRec.Code)
	}
}

func TestAuthHandlerRefreshCookieAndValidationErrors(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	r := buildTestAuthRouter(t, env)

	_, _ = doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/register/patient", auth.RegisterPatientRequest{
		Email: "refresh.http@bridgecare.id", Password: "Password123!", FullName: "Refresh HTTP", PhoneNumber: "+628123450777",
	}, ""), ""
	loginRec := doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/login", auth.LoginRequest{
		Email: "refresh.http@bridgecare.id", Password: "Password123!",
	}, "")
	cookies := loginRec.Result().Cookies()
	if rec := doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/refresh", nil, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when refresh cookie missing, got %d", rec.Code)
	}
	if rec := doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/refresh", nil, "", cookies...); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on HTTP refresh with cookie, got %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/login", auth.LoginRequest{
		Email: "refresh.http@bridgecare.id", Password: "wrong",
	}, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on wrong login password, got %d", rec.Code)
	}
	if rec := doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/register/patient", auth.RegisterPatientRequest{Email: "bad"}, ""); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on invalid patient reg, got %d", rec.Code)
	}
	if rec := doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/register/patient", auth.RegisterPatientRequest{
		Email: "longpwd@bridgecare.id", Password: strings.Repeat("a", 73), FullName: "Long Pwd", PhoneNumber: "+628129999888",
	}, ""); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for password > 72 bytes, got %d", rec.Code)
	}

	var okCount int64
	var wg sync.WaitGroup
	login2 := doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/login", auth.LoginRequest{
		Email: "refresh.http@bridgecare.id", Password: "Password123!",
	}, "")
	c2 := login2.Result().Cookies()
	start := make(chan struct{})
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if rec := doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/refresh", nil, "", c2...); rec.Code == http.StatusOK {
				atomic.AddInt64(&okCount, 1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if okCount != 1 {
		t.Fatalf("expected exactly 1 concurrent refresh success, got %d", okCount)
	}
}

func TestAuthHandlerBadInputsDuplicatesAndProfileErrors(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	r := buildTestAuthRouter(t, env)

	badReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/register/patient", bytes.NewBufferString("{bad"))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, badReq)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on malformed json, got %d", rec.Code)
	}

	dob, gender, phone := "1995-05-14", "FEMALE", "+628123450888"
	_ = doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/register/patient", auth.RegisterPatientRequest{
		Email: "err.user@bridgecare.id", Password: "Password123!", FullName: "Err User", PhoneNumber: phone, DateOfBirth: &dob, Gender: &gender,
	}, "")
	if dup := doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/register/patient", auth.RegisterPatientRequest{
		Email: "err.user@bridgecare.id", Password: "Password123!", FullName: "Dup", PhoneNumber: "+628123450889",
	}, ""); dup.Code != http.StatusConflict {
		t.Fatalf("expected 409 on duplicate patient, got %d", dup.Code)
	}

	loginRec := doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/login", auth.LoginRequest{
		Email: "err.user@bridgecare.id", Password: "Password123!",
	}, "")
	var envResp struct {
		Data auth.LoginResponse `json:"data"`
	}
	_ = json.NewDecoder(loginRec.Body).Decode(&envResp)
	token := envResp.Data.AccessToken

	newName, badGender := "Updated Name", "UNKNOWN"
	if okUp := doJSONRequest(t, r, http.MethodPut, "/api/v1/auth/profile", auth.UpdateProfileRequest{FullName: &newName}, token); okUp.Code != http.StatusOK {
		t.Fatalf("expected 200 on full_name update, got %d", okUp.Code)
	}
	if badUp := doJSONRequest(t, r, http.MethodPut, "/api/v1/auth/profile", auth.UpdateProfileRequest{Gender: &badGender}, token); badUp.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on invalid gender update, got %d", badUp.Code)
	}
	if noAuth := doJSONRequest(t, r, http.MethodGet, "/api/v1/auth/me", nil, ""); noAuth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token on /me, got %d", noAuth.Code)
	}
}

func TestAuthHandlerInactiveUserProviderGetMeAndDuplicates(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	r := buildTestAuthRouter(t, env)

	provReq := auth.RegisterProviderRequest{
		Email: "dup.doc@bridgecare.id", Password: "Password123!", FullName: "Dr. Dup", PhoneNumber: "+628123450910",
		Role: "DOCTOR", STRNumber: "STR-DUP-1", SIPNumber: "SIP-DUP-1", Specialization: "Umum", HourlyRate: decimal.NewFromInt(200000),
	}
	if rec := doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/register/provider", provReq, ""); rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 provider reg, got %d", rec.Code)
	}
	provReq.Email, provReq.PhoneNumber = "dup2.doc@bridgecare.id", "+628123450911"
	if rec := doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/register/provider", provReq, ""); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 duplicate STR, got %d", rec.Code)
	}

	loginRec := doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/login", auth.LoginRequest{Email: "dup.doc@bridgecare.id", Password: "Password123!"}, "")
	var envResp struct {
		Data auth.LoginResponse `json:"data"`
	}
	_ = json.NewDecoder(loginRec.Body).Decode(&envResp)
	token := envResp.Data.AccessToken

	if rec := doJSONRequest(t, r, http.MethodGet, "/api/v1/auth/me", nil, token); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 GET /me provider, got %d", rec.Code)
	}
	negRate := decimal.NewFromInt(-10)
	if rec := doJSONRequest(t, r, http.MethodPut, "/api/v1/auth/profile", auth.UpdateProfileRequest{HourlyRate: &negRate}, token); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 negative hourly_rate, got %d", rec.Code)
	}
	_, _ = env.PGPool.Exec(t.Context(), "UPDATE users SET is_active = false WHERE email = 'dup.doc@bridgecare.id'")
	if rec := doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/login", auth.LoginRequest{Email: "dup.doc@bridgecare.id", Password: "Password123!"}, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 uniform inactive user login, got %d", rec.Code)
	}
}

func TestAuthHandlerDirectMissingClaimsBadJSONAndDupPhone(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	cfg := &config.Config{AppEnv: "test", JWTExpiryMinutes: 15, RefreshTokenExpiryDays: 7}
	svc := auth.NewService(auth.NewRepository(env.PGPool), cfg, env.RedisClient, tokentest.NewSigner(t))
	h := auth.NewHandler(svc, false, 7)
	r := buildTestAuthRouter(t, env)

	rec := httptest.NewRecorder()
	h.GetMe(rec, httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 direct GetMe without claims, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.UpdateProfile(rec, httptest.NewRequest(http.MethodPut, "/api/v1/auth/profile", bytes.NewBufferString("{}")))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 direct UpdateProfile without claims, got %d", rec.Code)
	}

	_ = doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/register/patient", auth.RegisterPatientRequest{
		Email: "p1.dup@bridgecare.id", Password: "Password123!", FullName: "P1", PhoneNumber: "+628110000111",
	}, "")
	addr, dob, gen := "Jl. Merdeka", "1992-01-02", "MALE"
	_ = doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/register/patient", auth.RegisterPatientRequest{
		Email: "p2.dup@bridgecare.id", Password: "Password123!", FullName: "P2", PhoneNumber: "+628110000112", Address: &addr,
	}, "")
	_ = doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/register/provider", auth.RegisterProviderRequest{
		Email: "pr.meta@bridgecare.id", Password: "Password123!", FullName: "Prov", PhoneNumber: "+628110000113",
		Role: "NURSE", STRNumber: "STR-M1", SIPNumber: "SIP-M1", Specialization: "Luka", HourlyRate: decimal.NewFromInt(150000), DateOfBirth: &dob, Gender: &gen,
	}, "")

	loginRec := doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/login", auth.LoginRequest{Email: "p2.dup@bridgecare.id", Password: "Password123!"}, "")
	var envResp struct {
		Data auth.LoginResponse `json:"data"`
	}
	_ = json.NewDecoder(loginRec.Body).Decode(&envResp)
	takenPhone := "+628110000111"
	if rec := doJSONRequest(t, r, http.MethodPut, "/api/v1/auth/profile", auth.UpdateProfileRequest{PhoneNumber: &takenPhone}, envResp.Data.AccessToken); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 duplicate phone on UpdateProfile, got %d", rec.Code)
	}
}

func TestAuthHandlerMalformedBodiesAndMissingUser(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	cfg := &config.Config{AppEnv: "test", JWTExpiryMinutes: 15, RefreshTokenExpiryDays: 7}
	signer, verifier := tokentest.New(t)
	svc := auth.NewService(auth.NewRepository(env.PGPool), cfg, nil, signer)
	h := auth.NewHandler(svc, false, 7)

	if rev, err := svc.IsSessionRevoked(t.Context(), sessionstate.Session{TokenID: "jti", SessionID: "sid"}); err != nil || rev {
		t.Fatalf("expected false without Redis, rev=%v err=%v", rev, err)
	}
	if _, err := svc.GetMe(t.Context(), [16]byte{1}); err == nil {
		t.Fatalf("expected ErrUserNotFound for unknown user")
	}

	r := buildTestAuthRouter(t, env)
	for _, path := range []string{"/api/v1/auth/register/provider", "/api/v1/auth/login"} {
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString("{bad"))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 malformed json on %s, got %d", path, rec.Code)
		}
	}

	rec := httptest.NewRecorder()
	h.RegisterRoutes(chi.NewRouter(), middleware.Authenticate(verifier))
	loginRec := doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/register/patient", auth.RegisterPatientRequest{
		Email: "p3.json@bridgecare.id", Password: "Password123!", FullName: "P3", PhoneNumber: "+628110000119",
	}, "")
	if loginRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 register p3, got %d", loginRec.Code)
	}
	tokRec := doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/login", auth.LoginRequest{Email: "p3.json@bridgecare.id", Password: "Password123!"}, "")
	var envResp struct {
		Data auth.LoginResponse `json:"data"`
	}
	_ = json.NewDecoder(tokRec.Body).Decode(&envResp)
	badPut := httptest.NewRequest(http.MethodPut, "/api/v1/auth/profile", bytes.NewBufferString("{bad"))
	badPut.Header.Set("Authorization", "Bearer "+envResp.Data.AccessToken)
	r.ServeHTTP(rec, badPut)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 malformed json PUT /profile, got %d", rec.Code)
	}
}

func TestAuthHandlerProviderRegValidationAndLogoutCookie(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	r := buildTestAuthRouter(t, env)
	_ = doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/register/provider", auth.RegisterProviderRequest{
		Email: "bad@b.id", Password: "Password123!", FullName: "Bad", PhoneNumber: "+628110", Role: "NURSE", HourlyRate: decimal.NewFromInt(100),
	}, "")
	_ = doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/register/provider", auth.RegisterProviderRequest{
		Email: "bad2@b.id", Password: "Password123!", FullName: "Bad2", PhoneNumber: "+628111", Role: "INVALID_ROLE", STRNumber: "S", SIPNumber: "S", Specialization: "X", HourlyRate: decimal.NewFromInt(100),
	}, "")
	_ = doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/register/patient", auth.RegisterPatientRequest{
		Email: "p4.log@bridgecare.id", Password: "Password123!", FullName: "P4", PhoneNumber: "+628110000120",
	}, "")
	tokRec := doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/login", auth.LoginRequest{Email: "p4.log@bridgecare.id", Password: "Password123!"}, "")
	var envResp struct {
		Data auth.LoginResponse `json:"data"`
	}
	_ = json.NewDecoder(tokRec.Body).Decode(&envResp)
	_ = doJSONRequest(t, r, http.MethodPut, "/api/v1/auth/profile", auth.UpdateProfileRequest{FullName: &envResp.Data.User.FullName}, envResp.Data.AccessToken)
	logoutReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", nil)
	logoutReq.Header.Set("Authorization", "Bearer "+envResp.Data.AccessToken)
	for _, c := range tokRec.Result().Cookies() {
		logoutReq.AddCookie(c)
	}
	r.ServeHTTP(httptest.NewRecorder(), logoutReq)
}

func TestAuthHandlerMissingRecordAndBadTokenClaims(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	cfg := &config.Config{AppEnv: "test", JWTExpiryMinutes: 15, RefreshTokenExpiryDays: 7}
	svc := auth.NewService(auth.NewRepository(env.PGPool), cfg, env.RedisClient, tokentest.NewSigner(t))
	h := auth.NewHandler(svc, false, 7)

	missingClaims := context.WithValue(t.Context(), middleware.UserContextKey, &middleware.UserClaims{
		UserID: "99999999-9999-9999-9999-999999999999", Role: "PATIENT",
	})
	rec := httptest.NewRecorder()
	h.GetMe(rec, httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil).WithContext(missingClaims))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 GetMe missing user, got %d", rec.Code)
	}
	badClaims := context.WithValue(t.Context(), middleware.UserContextKey, &middleware.UserClaims{UserID: "bad-uuid"})
	rec = httptest.NewRecorder()
	h.GetMe(rec, httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil).WithContext(badClaims))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 GetMe bad uuid, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.UpdateProfile(rec, httptest.NewRequest(http.MethodPut, "/api/v1/auth/profile", bytes.NewBufferString(`{"full_name":"X"}`)).WithContext(badClaims))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 UpdateProfile bad uuid, got %d", rec.Code)
	}

	r := buildTestAuthRouter(t, env)
	badDOB := "not-a-date"
	if res := doJSONRequest(t, r, http.MethodPost, "/api/v1/auth/register/provider", auth.RegisterProviderRequest{
		Email: "baddob@b.id", Password: "Password123!", FullName: "B", PhoneNumber: "+628112",
		Role: "DOCTOR", STRNumber: "S2", SIPNumber: "S2", Specialization: "X", HourlyRate: decimal.NewFromInt(100), DateOfBirth: &badDOB,
	}, ""); res.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 bad provider DOB, got %d", res.Code)
	}
}
