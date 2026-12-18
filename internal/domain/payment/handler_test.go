package payment_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/domain/payment"
	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/testutil"
)

func buildPaymentRouter(env *testutil.TestEnv) (*chi.Mux, string, string) {
	cfg := &config.Config{
		AppEnv:            "test",
		JWTSecret:         "payment-handler-jwt-secret",
		MidtransServerKey: "payment-handler-midtrans-key",
	}
	svc := payment.NewService(payment.NewRepository(env.PGPool), cfg, env.RedisClient)
	h := payment.NewHandler(svc)
	r := chi.NewRouter()
	h.RegisterRoutes(r, middleware.Authenticate(cfg.JWTSecret))
	return r, cfg.JWTSecret, cfg.MidtransServerKey
}

func signPaymentJWT(t *testing.T, secret string, userID string, role string) string {
	t.Helper()
	claims := &middleware.UserClaims{
		UserID:    userID,
		Role:      role,
		TokenType: "access",
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        uuid.NewString(),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
	}
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(secret))
	if err != nil {
		t.Fatalf("sign jwt error: %v", err)
	}
	return tok
}

func doPaymentHTTP(t *testing.T, r http.Handler, method string, path string, body any, bearer string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode body error: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestPaymentHandlerWebhookListAndABAC(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	ctx := context.Background()
	_, orderID := seedPendingBookingPayment(ctx, t, env, 14, decimal.NewFromInt(200000), "PENDING_PAYMENT")
	r, jwtSecret, serverKey := buildPaymentRouter(env)

	badHook := payment.MidtransWebhookPayload{
		OrderID: orderID, StatusCode: "200", GrossAmount: "200000.00", TransactionStatus: "settlement", SignatureKey: "wrong",
	}
	if rec := doPaymentHTTP(t, r, http.MethodPost, "/api/v1/payments/midtrans-webhook", badHook, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on invalid webhook signature, got %d", rec.Code)
	}

	goodHook := badHook
	goodHook.SignatureKey = signMidtransTest(orderID, "200", "200000.00", serverKey)
	if rec := doPaymentHTTP(t, r, http.MethodPost, "/api/v1/payments/webhooks/midtrans", goodHook, ""); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on signed webhook, got %d body=%s", rec.Code, rec.Body.String())
	}

	ownerToken := signPaymentJWT(t, jwtSecret, "60000000-0000-0000-0000-000000000006", "PATIENT")
	otherToken := signPaymentJWT(t, jwtSecret, uuid.NewString(), "PATIENT")
	adminToken := signPaymentJWT(t, jwtSecret, "10000000-0000-0000-0000-000000000001", "ADMIN")

	if rec := doPaymentHTTP(t, r, http.MethodGet, "/api/v1/payments/"+orderID, nil, otherToken); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 IDOR on other patient payment get, got %d", rec.Code)
	}
	if rec := doPaymentHTTP(t, r, http.MethodGet, "/api/v1/payments/"+orderID, nil, ownerToken); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on owner payment get, got %d", rec.Code)
	}
	if rec := doPaymentHTTP(t, r, http.MethodGet, "/api/v1/payments?service_type=BOOKING", nil, adminToken); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on admin payment list, got %d", rec.Code)
	}
}

func TestPaymentHandlerSnapAndErrorBranches(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	ctx := context.Background()
	bID, _ := seedPendingBookingPayment(ctx, t, env, 17, decimal.NewFromInt(200000), "PENDING_PAYMENT")
	r, jwtSecret, serverKey := buildPaymentRouter(env)
	patientToken := signPaymentJWT(t, jwtSecret, "60000000-0000-0000-0000-000000000006", "PATIENT")
	driverToken := signPaymentJWT(t, jwtSecret, "40000000-0000-0000-0000-000000000004", "AMBULANCE_DRIVER")

	snapSvc := payment.NewService(payment.NewRepository(env.PGPool), &config.Config{AppEnv: "development"}, env.RedisClient)
	snapHandler := payment.NewHandler(snapSvc)
	snapRouter := chi.NewRouter()
	snapHandler.RegisterRoutes(snapRouter, middleware.Authenticate(jwtSecret))
	if rec := doPaymentHTTP(t, snapRouter, http.MethodPost, "/api/v1/payments/snap-token", payment.CreateSnapTokenRequest{
		OrderID: "ORDER-SNAP-NEW", BookingID: &bID, GrossAmount: decimal.NewFromInt(200000),
	}, patientToken); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on create snap token, got %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doPaymentHTTP(t, snapRouter, http.MethodPost, "/api/v1/payments/snap-token", payment.CreateSnapTokenRequest{OrderID: ""}, patientToken); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on invalid snap request, got %d", rec.Code)
	}

	if rec := doPaymentHTTP(t, r, http.MethodGet, "/api/v1/payments", nil, driverToken); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for driver payment list, got %d", rec.Code)
	}
	if rec := doPaymentHTTP(t, r, http.MethodGet, "/api/v1/payments/UNKNOWN-ORDER", nil, patientToken); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on unknown order payment get, got %d", rec.Code)
	}
	missingHook := payment.MidtransWebhookPayload{
		OrderID: "ORDER-404", StatusCode: "200", GrossAmount: "100000.00", TransactionStatus: "settlement",
		SignatureKey: signMidtransTest("ORDER-404", "200", "100000.00", serverKey),
	}
	if rec := doPaymentHTTP(t, r, http.MethodPost, "/api/v1/payments/midtrans-webhook", missingHook, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on webhook unknown order, got %d", rec.Code)
	}
}

func TestPaymentHandlerBadJSONAndAmountMismatch(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	ctx := context.Background()
	_, orderID := seedPendingBookingPayment(ctx, t, env, 16, decimal.NewFromInt(200000), "PENDING_PAYMENT")
	r, jwtSecret, serverKey := buildPaymentRouter(env)
	adminToken := signPaymentJWT(t, jwtSecret, "10000000-0000-0000-0000-000000000001", "ADMIN")

	req := httptest.NewRequest(http.MethodPost, "/api/v1/payments/midtrans-webhook", bytes.NewBufferString("{bad"))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on malformed webhook json, got %d", rec.Code)
	}

	mismatchHook := payment.MidtransWebhookPayload{
		OrderID: orderID, StatusCode: "200", GrossAmount: "100000.00", TransactionStatus: "settlement",
		SignatureKey: signMidtransTest(orderID, "200", "100000.00", serverKey),
	}
	if rec := doPaymentHTTP(t, r, http.MethodPost, "/api/v1/payments/midtrans-webhook", mismatchHook, ""); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on amount mismatch, got %d", rec.Code)
	}
	if rec := doPaymentHTTP(t, r, http.MethodGet, "/api/v1/payments?page=1&limit=500", nil, adminToken); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on admin capped list, got %d", rec.Code)
	}
}

func TestPaymentHandlerWebhookMutexConflictAndMissingClaims(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	ctx := context.Background()
	_, orderID := seedPendingBookingPayment(ctx, t, env, 17, decimal.NewFromInt(200000), "PENDING_PAYMENT")
	r, _, serverKey := buildPaymentRouter(env)

	h := payment.NewHandler(payment.NewService(payment.NewRepository(env.PGPool), &config.Config{MidtransServerKey: serverKey}, env.RedisClient))
	rec := httptest.NewRecorder()
	h.ListPayments(rec, httptest.NewRequest(http.MethodGet, "/api/v1/payments", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 ListPayments without claims, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.CreateSnapToken(rec, httptest.NewRequest(http.MethodPost, "/api/v1/payments/snap-token", bytes.NewBufferString("{bad")))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 CreateSnapToken malformed json, got %d", rec.Code)
	}

	_ = env.RedisClient.Set(ctx, "lock:webhook:"+orderID, "other-worker-token", 30*time.Second).Err()
	lockHook := payment.MidtransWebhookPayload{
		OrderID: orderID, StatusCode: "200", GrossAmount: "200000.00", TransactionStatus: "settlement",
		SignatureKey: signMidtransTest(orderID, "200", "200000.00", serverKey),
	}
	if rec := doPaymentHTTP(t, r, http.MethodPost, "/api/v1/payments/midtrans-webhook", lockHook, ""); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 when webhook lock is held, got %d", rec.Code)
	}
}

func TestPaymentHandlerDirectClaimsAndMultiTargetValidation(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	ctx := context.Background()
	bID, orderID := seedPendingBookingPayment(ctx, t, env, 9, decimal.NewFromInt(200000), "PENDING_PAYMENT")
	svc := payment.NewService(payment.NewRepository(env.PGPool), &config.Config{AppEnv: "development"}, nil)
	h := payment.NewHandler(svc)

	rec := httptest.NewRecorder()
	h.GetPayment(rec, httptest.NewRequest(http.MethodGet, "/api/v1/payments/"+orderID, nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 direct GetPayment without claims, got %d", rec.Code)
	}

	cID := uuid.New()
	if _, err := svc.CreateSnapTransaction(ctx, &payment.CreateSnapTokenRequest{
		OrderID: "ORD-2", BookingID: &bID, ConsultationID: &cID, GrossAmount: decimal.NewFromInt(100000),
	}); err == nil {
		t.Fatalf("expected validation error when two service IDs supplied")
	}

	badClaimCtx := context.WithValue(context.Background(), middleware.UserContextKey, &middleware.UserClaims{UserID: "not-a-uuid", Role: "PATIENT"})
	rec = httptest.NewRecorder()
	h.ListPayments(rec, httptest.NewRequest(http.MethodGet, "/api/v1/payments", nil).WithContext(badClaimCtx))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid claim user UUID, got %d", rec.Code)
	}
}
