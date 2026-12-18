package e2e_test

import (
	"bytes"
	"context"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/domain/auth"
	"github.com/bridge-care/backend/internal/domain/booking"
	"github.com/bridge-care/backend/internal/domain/payment"
	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/testutil"
)

type e2eSuite struct {
	env       *testutil.TestEnv
	router    *chi.Mux
	serverKey string
}

type stubE2ESnapGateway struct{}

func (s *stubE2ESnapGateway) CreateTransaction(_ context.Context, req *payment.CreateSnapTokenRequest) (*payment.CreateSnapTokenResponse, error) {
	return &payment.CreateSnapTokenResponse{
		OrderID:     req.OrderID,
		Token:       "snap-e2e-" + req.OrderID,
		RedirectURL: "https://app.sandbox.midtrans.com/snap/v2/vtweb/" + req.OrderID,
	}, nil
}

func setupE2ESuite(t *testing.T) *e2eSuite {
	t.Helper()
	env := testutil.SetupTestEnv(t)
	if err := database.SeedAll(context.Background(), env.PGPool); err != nil {
		t.Fatalf("seed e2e db error: %v", err)
	}
	cfg := &config.Config{
		AppEnv:                 "test",
		JWTSecret:              "e2e-access-secret-32-characters-min",
		JWTRefreshSecret:       "e2e-refresh-secret-32-characters-min",
		JWTExpiryMinutes:       15,
		RefreshTokenExpiryDays: 7,
		MidtransServerKey:      "e2e-midtrans-server-key",
	}
	authSvc := auth.NewService(auth.NewRepository(env.PGPool), cfg, env.RedisClient)
	paySvc := payment.NewService(payment.NewRepository(env.PGPool), cfg, env.RedisClient, &stubE2ESnapGateway{})
	bkgSvc := booking.NewService(booking.NewRepository(env.PGPool), env.RedisClient, paySvc)

	r := chi.NewRouter()
	authMW := middleware.Authenticate(cfg.JWTSecret, authSvc)
	auth.NewHandler(authSvc, false).RegisterRoutes(r, authMW)
	booking.NewHandler(bkgSvc).RegisterRoutes(r, authMW)
	payment.NewHandler(paySvc).RegisterRoutes(r, authMW)

	return &e2eSuite{env: env, router: r, serverKey: cfg.MidtransServerKey}
}

func (s *e2eSuite) doRequest(method string, path string, body any, bearer string) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	s.router.ServeHTTP(rec, req)
	return rec
}

func (s *e2eSuite) loginSeededPatient(t *testing.T) string {
	t.Helper()
	rec := s.doRequest(http.MethodPost, "/api/v1/auth/login", auth.LoginRequest{
		Email:    "sarah.santoso@bridgecare.id",
		Password: "Patient123!",
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("login seeded patient failed code=%d body=%s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data auth.LoginResponse `json:"data"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&env); err != nil {
		t.Fatalf("decode login error: %v", err)
	}
	return env.Data.AccessToken
}

func signE2EWebhook(orderID, statusCode, grossAmount, key string) string {
	sum := sha512.Sum512([]byte(orderID + statusCode + grossAmount + key))
	return hex.EncodeToString(sum[:])
}

func tomorrowJakartaHour(hour int) time.Time {
	loc := time.FixedZone("Asia/Jakarta", 7*3600)
	base := time.Now().In(loc).Add(24 * time.Hour)
	return time.Date(base.Year(), base.Month(), base.Day(), hour, 0, 0, 0, loc)
}

func TestE2E100ConcurrentIdenticalSlotRequests(t *testing.T) {
	s := setupE2ESuite(t)
	token := s.loginSeededPatient(t)
	nurseProviderID := uuid.MustParse("31000000-0000-0000-0000-000000000003")
	start := tomorrowJakartaHour(9)

	var createdCount, conflictCount, unexpectedCount int64
	var wg sync.WaitGroup
	barrier := make(chan struct{})

	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-barrier
			rec := s.doRequest(http.MethodPost, "/api/v1/bookings", booking.CreateBookingRequest{
				HealthcareProviderID: nurseProviderID,
				StartTime:            start,
				EndTime:              start.Add(2 * time.Hour),
				ServiceAddress:       "Jl. Thamrin No. 1, Jakarta",
			}, token)
			switch rec.Code {
			case http.StatusCreated:
				atomic.AddInt64(&createdCount, 1)
			case http.StatusConflict:
				atomic.AddInt64(&conflictCount, 1)
			default:
				atomic.AddInt64(&unexpectedCount, 1)
			}
		}()
	}
	close(barrier)
	wg.Wait()

	if createdCount != 1 || conflictCount != 99 || unexpectedCount != 0 {
		t.Fatalf("expected 1 created and 99 conflicts, got created=%d conflict=%d unexpected=%d", createdCount, conflictCount, unexpectedCount)
	}

	var dbCount int
	if err := s.env.PGPool.QueryRow(context.Background(), "SELECT COUNT(*) FROM home_care_bookings").Scan(&dbCount); err != nil || dbCount != 1 {
		t.Fatalf("expected 1 persisted booking, got %d err=%v", dbCount, err)
	}
}

func (s *e2eSuite) fireConcurrentWebhooks(hook payment.MidtransWebhookPayload) [2]int {
	var wg sync.WaitGroup
	var hookCodes [2]int
	hookBarrier := make(chan struct{})
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-hookBarrier
			resp := s.doRequest(http.MethodPost, "/api/v1/payments/webhooks/midtrans", hook, "")
			hookCodes[idx] = resp.Code
		}(i)
	}
	close(hookBarrier)
	wg.Wait()
	return hookCodes
}

func TestE2EDuplicateWebhookIdempotency(t *testing.T) {
	s := setupE2ESuite(t)
	token := s.loginSeededPatient(t)
	nurseProviderID := uuid.MustParse("31000000-0000-0000-0000-000000000003")
	start := tomorrowJakartaHour(12)

	rec := s.doRequest(http.MethodPost, "/api/v1/bookings", booking.CreateBookingRequest{
		HealthcareProviderID: nurseProviderID, StartTime: start, EndTime: start.Add(time.Hour), ServiceAddress: "Jakarta Pusat",
	}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 on create booking, got %d", rec.Code)
	}
	var createEnv struct {
		Data booking.CreateBookingResponse `json:"data"`
	}
	_ = json.NewDecoder(rec.Body).Decode(&createEnv)

	gross := createEnv.Data.TotalPrice.StringFixed(2)
	hook := buildSignedHook(createEnv.Data.PaymentDetails.OrderID, createEnv.Data.TotalPrice, s.serverKey)
	_ = gross

	hookCodes := s.fireConcurrentWebhooks(hook)
	if hookCodes[0] != http.StatusOK || hookCodes[1] != http.StatusOK {
		t.Fatalf("expected both concurrent webhooks 200 OK, got %d and %d", hookCodes[0], hookCodes[1])
	}
	if seqDup := s.doRequest(http.MethodPost, "/api/v1/payments/webhooks/midtrans", hook, ""); seqDup.Code != http.StatusOK {
		t.Fatalf("expected sequential duplicate webhook 200 OK, got %d", seqDup.Code)
	}

	var hookCount, ledgerCount int
	_ = s.env.PGPool.QueryRow(context.Background(), "SELECT COUNT(*) FROM payment_webhook_events WHERE order_id = $1", hook.OrderID).Scan(&hookCount)
	_ = s.env.PGPool.QueryRow(context.Background(), "SELECT COUNT(*) FROM financial_ledger_entries WHERE order_id = $1", hook.OrderID).Scan(&ledgerCount)
	if hookCount != 1 || ledgerCount > 1 {
		t.Fatalf("expected 1 webhook event and 0 duplicate ledger, hook=%d ledger=%d", hookCount, ledgerCount)
	}
}

func TestE2ELateWebhookCompensationRequiresRefund(t *testing.T) {
	s := setupE2ESuite(t)
	ctx := context.Background()
	patientID := uuid.MustParse("60000000-0000-0000-0000-000000000006")
	nurseProviderID := uuid.MustParse("31000000-0000-0000-0000-000000000003")
	start := tomorrowJakartaHour(14)
	end := start.Add(2 * time.Hour)
	amount := decimal.NewFromInt(400000)

	bookingA, orderA := insertE2EBookingPayment(ctx, t, s.env, patientID, nurseProviderID, start, end, amount, "PENDING_PAYMENT")
	bookingB, orderB := insertE2EBookingPayment(ctx, t, s.env, patientID, nurseProviderID, start, end, amount, "PENDING_PAYMENT")

	hookB := buildSignedHook(orderB, amount, s.serverKey)
	if rec := s.doRequest(http.MethodPost, "/api/v1/payments/webhooks/midtrans", hookB, ""); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 confirming booking B, got %d body=%s", rec.Code, rec.Body.String())
	}

	hookA := buildSignedHook(orderA, amount, s.serverKey)
	recA := s.doRequest(http.MethodPost, "/api/v1/payments/webhooks/midtrans", hookA, "")
	if recA.Code != http.StatusOK {
		t.Fatalf("expected 200 handling late overlap webhook A, got %d body=%s", recA.Code, recA.Body.String())
	}

	var statusA, statusB, reason, entryType string
	var balance decimal.Decimal
	_ = s.env.PGPool.QueryRow(ctx, "SELECT status::text FROM home_care_bookings WHERE id = $1", bookingA).Scan(&statusA)
	_ = s.env.PGPool.QueryRow(ctx, "SELECT status::text FROM home_care_bookings WHERE id = $1", bookingB).Scan(&statusB)
	_ = s.env.PGPool.QueryRow(ctx, "SELECT entry_type::text, reason_code, balance_after FROM financial_ledger_entries WHERE order_id = $1", orderA).Scan(&entryType, &reason, &balance)

	if statusB != "CONFIRMED" || statusA != "REQUIRES_REFUND" {
		t.Fatalf("expected B=CONFIRMED and A=REQUIRES_REFUND, got B=%s A=%s", statusB, statusA)
	}
	if entryType != "CREDIT" || reason != "LATE_SETTLEMENT_OVERLAP_REFUND" || !balance.GreaterThanOrEqual(amount) {
		t.Fatalf("expected chained CREDIT LATE_SETTLEMENT_OVERLAP_REFUND ledger entry, got type=%s reason=%s balance=%s", entryType, reason, balance)
	}
}

func TestE2ELateExpiredWebhookCompensation(t *testing.T) {
	s := setupE2ESuite(t)
	ctx := context.Background()
	patientID := uuid.MustParse("60000000-0000-0000-0000-000000000006")
	nurseProviderID := uuid.MustParse("31000000-0000-0000-0000-000000000003")
	start := tomorrowJakartaHour(16)
	end := start.Add(time.Hour)
	amount := decimal.NewFromInt(200000)

	bookingA, orderA := insertE2EBookingPayment(ctx, t, s.env, patientID, nurseProviderID, start, end, amount, "EXPIRED")
	bookingB, orderB := insertE2EBookingPayment(ctx, t, s.env, patientID, nurseProviderID, start, end, amount, "PENDING_PAYMENT")

	if recB := s.doRequest(http.MethodPost, "/api/v1/payments/webhooks/midtrans", buildSignedHook(orderB, amount, s.serverKey), ""); recB.Code != http.StatusOK {
		t.Fatalf("expected 200 confirming booking B, got %d", recB.Code)
	}
	if recA := s.doRequest(http.MethodPost, "/api/v1/payments/webhooks/midtrans", buildSignedHook(orderA, amount, s.serverKey), ""); recA.Code != http.StatusOK {
		t.Fatalf("expected 200 compensating expired booking A, got %d", recA.Code)
	}

	var statusA, statusB string
	var balance decimal.Decimal
	_ = s.env.PGPool.QueryRow(ctx, "SELECT status::text FROM home_care_bookings WHERE id = $1", bookingA).Scan(&statusA)
	_ = s.env.PGPool.QueryRow(ctx, "SELECT status::text FROM home_care_bookings WHERE id = $1", bookingB).Scan(&statusB)
	_ = s.env.PGPool.QueryRow(ctx, "SELECT balance_after FROM financial_ledger_entries WHERE order_id = $1", orderA).Scan(&balance)
	if statusA != "REQUIRES_REFUND" || statusB != "CONFIRMED" || !balance.Equal(decimal.NewFromInt(400000)) {
		t.Fatalf("expected A=REQUIRES_REFUND B=CONFIRMED balance=400000, got A=%s B=%s balance=%s", statusA, statusB, balance)
	}
}

func insertE2EBookingPayment(ctx context.Context, t *testing.T, env *testutil.TestEnv, patientID, providerID uuid.UUID, start, end time.Time, amount decimal.Decimal, status string) (uuid.UUID, string) {
	t.Helper()
	bID := uuid.New()
	code := "HC-E2E-" + bID.String()[:8]
	orderID := "ORDER-" + code
	_, err := env.PGPool.Exec(ctx, `
		INSERT INTO home_care_bookings (
			id, booking_code, patient_id, healthcare_provider_id, booking_period,
			service_address, service_latitude, service_longitude, base_price, total_price, status
		) VALUES ($1, $2, $3, $4, tstzrange($5, $6, '[)'), 'Jakarta', -6.2, 106.8, $7, $7, $8::booking_status_enum)
	`, bID, code, patientID, providerID, start, end, amount, status)
	if err != nil {
		t.Fatalf("insert e2e booking error: %v", err)
	}
	_, err = env.PGPool.Exec(ctx, `
		INSERT INTO payments (id, order_id, booking_id, gross_amount, currency, transaction_status, expiry_time)
		VALUES ($1, $2, $3, $4, 'IDR', 'PENDING', $5)
	`, uuid.New(), orderID, bID, amount, time.Now().UTC().Add(15*time.Minute))
	if err != nil {
		t.Fatalf("insert e2e payment error: %v", err)
	}
	return bID, orderID
}

func buildSignedHook(orderID string, amount decimal.Decimal, key string) payment.MidtransWebhookPayload {
	gross := amount.StringFixed(2)
	return payment.MidtransWebhookPayload{
		OrderID:           orderID,
		StatusCode:        "200",
		GrossAmount:       gross,
		PaymentType:       "qris",
		TransactionStatus: "settlement",
		SignatureKey:      signE2EWebhook(orderID, "200", gross, key),
	}
}
