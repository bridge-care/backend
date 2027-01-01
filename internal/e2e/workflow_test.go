package e2e_test

import (
	"bytes"
	"context"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	goredis "github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"

	paymentcontract "github.com/bridge-care/backend/internal/contracts/payment"
	"github.com/bridge-care/backend/internal/domain/auth"
	"github.com/bridge-care/backend/internal/domain/booking"
	"github.com/bridge-care/backend/internal/domain/consultation"
	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/platform/ordersaga"
	"github.com/bridge-care/backend/internal/platform/realtime"
	"github.com/bridge-care/backend/internal/platform/storage"
	"github.com/bridge-care/backend/internal/platform/token/tokentest"
	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/internal/testutil/sagatest"
	"github.com/bridge-care/backend/internal/worker"
	"github.com/bridge-care/backend/services/payment"
)

type e2eSuite struct {
	env       *testutil.TestEnv
	router    *chi.Mux
	serverKey string
}

type stubE2ESnapGateway struct{}

func (s *stubE2ESnapGateway) CreateSnapTransaction(ctx context.Context, req *paymentcontract.CreateSnapTokenRequest) (*paymentcontract.CreateSnapTokenResponse, error) {
	return s.CreateTransaction(ctx, req)
}

func (s *stubE2ESnapGateway) CreateTransaction(_ context.Context, req *paymentcontract.CreateSnapTokenRequest) (*paymentcontract.CreateSnapTokenResponse, error) {
	return &paymentcontract.CreateSnapTokenResponse{
		OrderID:     req.OrderID,
		Token:       "snap-e2e-" + req.OrderID,
		RedirectURL: "https://app.sandbox.midtrans.com/snap/v2/vtweb/" + req.OrderID,
	}, nil
}

func setupE2ESuite(t *testing.T) *e2eSuite {
	t.Helper()
	s := setupE2EOrders(t)
	sagatest.StartRelay(t, s.env)
	return s
}

func setupE2EOrders(t *testing.T, gateways ...payment.SnapGateway) *e2eSuite {
	if len(gateways) == 0 {
		gateways = []payment.SnapGateway{&stubE2ESnapGateway{}}
	}
	t.Helper()
	t.Setenv("USER_DEFAULT_PASSWORD", "E2ETestPass123!")
	env := testutil.SetupTestEnv(t)
	if err := database.SeedAll(context.Background(), env.PGPool); err != nil {
		t.Fatalf("seed e2e db error: %v", err)
	}
	cfg := &config.Config{
		AppEnv:                 "test",
		JWTExpiryMinutes:       15,
		RefreshTokenExpiryDays: 7,
		MidtransServerKey:      "e2e-midtrans-server-key",
	}
	signer, verifier := tokentest.New(t)
	authSvc := auth.NewService(auth.NewRepository(env.PGPool), cfg, env.RedisClient, signer)
	paySvc := payment.NewService(payment.NewRepository(env.PGPool), cfg, env.RedisClient, gateways...)
	bkgSvc := booking.NewService(booking.NewRepository(env.PGPool), env.RedisClient, paySvc)

	r := chi.NewRouter()
	authMW := middleware.Authenticate(verifier, authSvc)
	auth.NewHandler(authSvc, false, cfg.RefreshTokenExpiryDays).RegisterRoutes(r, authMW)
	checkoutMW := func(next http.Handler) http.Handler {
		return authMW(middleware.Idempotency(env.RedisClient, 24*time.Hour)(next))
	}
	booking.NewHandler(bkgSvc).RegisterRoutes(r, checkoutMW)
	consSvc := consultation.NewService(consultation.NewRepository(env.PGPool), env.RedisClient, paySvc, nil, cfg)
	consultation.NewHandler(consSvc, nil).RegisterRoutes(r, checkoutMW)
	payment.NewHandler(paySvc).RegisterRoutes(r, authMW)

	return &e2eSuite{env: env, router: r, serverKey: cfg.MidtransServerKey}
}

func (s *e2eSuite) doRequest(method string, path string, body any, bearer string, idempotencyKey ...string) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if len(idempotencyKey) != 0 {
		req.Header.Set("Idempotency-Key", idempotencyKey[0])
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	s.router.ServeHTTP(rec, req)
	return rec
}

func (s *e2eSuite) loginSeededPatient(t *testing.T) string {
	return s.loginE2EUser(t, "sarah.santoso@bridgecare.id", "E2ETestPass123!")
}

func (s *e2eSuite) loginE2EUser(t *testing.T, email, password string) string {
	t.Helper()
	rec := s.doRequest(http.MethodPost, "/api/v1/auth/login", auth.LoginRequest{
		Email:    email,
		Password: password,
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("login %s failed code=%d body=%s", email, rec.Code, rec.Body.String())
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

	sagatest.WaitStatus(t, s.env, "BOOKING", createEnv.Data.BookingID, "CONFIRMED")
	var hookCount, ledgerCount int
	_ = s.env.PGPool.QueryRow(context.Background(), "SELECT COUNT(*) FROM payment_webhook_events WHERE order_id = $1", hook.OrderID).Scan(&hookCount)
	_ = s.env.PGPool.QueryRow(context.Background(), "SELECT COUNT(*) FROM financial_ledger_entries WHERE order_id = $1", hook.OrderID).Scan(&ledgerCount)
	if hookCount != 1 || ledgerCount != 1 {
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

	sagatest.WaitStatus(t, s.env, "BOOKING", bookingB, "CONFIRMED")
	sagatest.WaitStatus(t, s.env, "BOOKING", bookingA, "REQUIRES_REFUND")
	var statusA, statusB, reason, entryType string
	var balance decimal.Decimal
	_ = s.env.PGPool.QueryRow(ctx, "SELECT status::text FROM home_care_bookings WHERE id = $1", bookingA).Scan(&statusA)
	_ = s.env.PGPool.QueryRow(ctx, "SELECT status::text FROM home_care_bookings WHERE id = $1", bookingB).Scan(&statusB)
	_ = s.env.PGPool.QueryRow(ctx, "SELECT entry_type::text, reason_code, balance_after FROM financial_ledger_entries WHERE order_id = $1", orderA).Scan(&entryType, &reason, &balance)

	if statusB != "CONFIRMED" || statusA != "REQUIRES_REFUND" {
		t.Fatalf("expected B=CONFIRMED and A=REQUIRES_REFUND, got B=%s A=%s", statusB, statusA)
	}
	if entryType != "CREDIT" || reason != "PAYMENT_SETTLEMENT" || !balance.GreaterThanOrEqual(amount) {
		t.Fatalf("expected chained CREDIT PAYMENT_SETTLEMENT ledger entry, got type=%s reason=%s balance=%s", entryType, reason, balance)
	}
	if err := s.env.PGPool.QueryRow(ctx, `SELECT refund_reason FROM payment_orders WHERE order_type = 'BOOKING' AND order_ref = $1`, bookingA).Scan(&reason); err != nil || reason != "LATE_SETTLEMENT_OVERLAP_REFUND" {
		t.Fatalf("expected overlap reason in order copy: %q %v", reason, err)
	}
	pay := payment.NewService(payment.NewRepository(s.env.PGPool), &config.Config{}, s.env.RedisClient)
	if _, err := pay.Refund(ctx, orderA, "manual"); err != nil {
		t.Fatal(err)
	}
	sagatest.WaitStatus(t, s.env, "BOOKING", bookingA, "REFUNDED")
	assertLedger(t, s.env, 3, amount)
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

	sagatest.WaitStatus(t, s.env, "BOOKING", bookingB, "CONFIRMED")
	sagatest.WaitStatus(t, s.env, "BOOKING", bookingA, "REQUIRES_REFUND")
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
	sagatest.PublishFixture(t, env, ordersaga.Booking, bID)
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

func TestE2EConsultationWebSocketFullLifespan(t *testing.T) {
	t.Setenv("USER_DEFAULT_PASSWORD", "E2ETestPass123!")
	env := testutil.SetupTestEnv(t)
	sagatest.StartRelay(t, env)
	ctx := context.Background()
	if err := database.SeedAll(ctx, env.PGPool); err != nil {
		t.Fatalf("seed e2e db error: %v", err)
	}
	cfg := &config.Config{
		AppEnv:                 "test",
		JWTExpiryMinutes:       15,
		RefreshTokenExpiryDays: 7,
		MidtransServerKey:      "e2e-ws-midtrans-server-key",
		AllowedOrigins:         []string{"http://localhost:5173"},
	}

	signer, verifier := tokentest.New(t)
	authSvc := auth.NewService(auth.NewRepository(env.PGPool), cfg, env.RedisClient, signer)
	paySvc := payment.NewService(payment.NewRepository(env.PGPool), cfg, env.RedisClient, &stubE2ESnapGateway{})
	broker := realtime.NewBroker(env.RedisClient)
	consSvc := consultation.NewService(consultation.NewRepository(env.PGPool), env.RedisClient, paySvc, broker, cfg)
	hub := consultation.NewHub(consSvc, broker, cfg.AllowedOrigins)
	go hub.Run()
	t.Cleanup(hub.Stop)

	r := chi.NewRouter()
	authMW := middleware.Authenticate(verifier, authSvc)
	auth.NewHandler(authSvc, false, cfg.RefreshTokenExpiryDays).RegisterRoutes(r, authMW)
	payment.NewHandler(paySvc).RegisterRoutes(r, authMW)
	consultation.NewHandler(consSvc, hub).RegisterRoutes(r, authMW)

	storage.NewHandler(storage.NewFileStorage(t.TempDir(), "/api/v1/uploads", 1<<20), storage.NewRepository(env.PGPool, consultation.NewRepository(env.PGPool))).RegisterRoutes(r, authMW)

	s := &e2eSuite{env: env, router: r, serverKey: cfg.MidtransServerKey}
	patientTok := s.loginE2EUser(t, "sarah.santoso@bridgecare.id", "E2ETestPass123!")
	doctorTok := s.loginE2EUser(t, "doctor.handoko@bridgecare.id", "E2ETestPass123!")

	loc := time.FixedZone("Asia/Jakarta", 7*3600)
	nowJKT := time.Now().In(loc)
	schedRec := s.doRequest(http.MethodPut, "/api/v1/doctors/me/schedules", consultation.UpsertDoctorSchedulesRequest{
		Schedules: []consultation.UpsertScheduleItem{
			{DayOfWeek: int(nowJKT.Weekday()), StartTime: "00:00", EndTime: "23:59", MaxQuota: 5, IsActive: true},
		},
	}, doctorTok)
	if schedRec.Code != http.StatusOK {
		t.Fatalf("expected 200 putting doctor schedules, got %d body=%s", schedRec.Code, schedRec.Body.String())
	}

	doctorProvID := uuid.MustParse("21000000-0000-0000-0000-000000000002")
	createRec := s.doRequest(http.MethodPost, "/api/v1/consultations", consultation.CreateConsultationRequest{
		DoctorID: doctorProvID,
	}, patientTok)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 creating consultation, got %d body=%s", createRec.Code, createRec.Body.String())
	}
	var createEnv struct {
		Data consultation.CreateConsultationResponse `json:"data"`
	}
	_ = json.NewDecoder(createRec.Body).Decode(&createEnv)
	consID := createEnv.Data.ConsultationID

	pendingTicketRec := s.doRequest(http.MethodPost, "/api/v1/consultations/"+consID.String()+"/ws-ticket", nil, patientTok)
	if pendingTicketRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 requesting ws-ticket while PENDING_PAYMENT, got %d", pendingTicketRec.Code)
	}

	hook := buildSignedHook(createEnv.Data.PaymentDetails.OrderID, createEnv.Data.Price, s.serverKey)
	if hookRec := s.doRequest(http.MethodPost, "/api/v1/payments/webhooks/midtrans", hook, ""); hookRec.Code != http.StatusOK {
		t.Fatalf("expected 200 settling consultation payment, got %d body=%s", hookRec.Code, hookRec.Body.String())
	}

	sagatest.WaitStatus(t, env, "CONSULTATION", consID, "PAID_WAITING_DOCTOR")

	pTicket := issueE2EWSTicket(t, s, consID, patientTok)
	dTicket := issueE2EWSTicket(t, s, consID, doctorTok)

	srv := httptest.NewServer(r)
	defer srv.Close()
	wsBase := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/consultations?ticket="
	originHdr := http.Header{"Origin": []string{"http://localhost:5173"}}

	pConn, _, err := websocket.DefaultDialer.Dial(wsBase+pTicket, originHdr)
	if err != nil {
		t.Fatalf("dial patient ws error: %v", err)
	}
	defer func() { _ = pConn.Close() }()

	if _, respReplay, err := websocket.DefaultDialer.Dial(wsBase+pTicket, originHdr); err == nil {
		t.Fatalf("expected replay ticket dial to fail, got status=%v", respReplay)
	}

	dConn, _, err := websocket.DefaultDialer.Dial(wsBase+dTicket, originHdr)
	if err != nil {
		t.Fatalf("dial doctor ws error: %v", err)
	}
	defer func() { _ = dConn.Close() }()

	engaged := waitForE2EWSEvent(t, pConn, "SESSION_ENGAGED")
	if engaged.Event != "SESSION_ENGAGED" {
		t.Fatalf("expected SESSION_ENGAGED, got %s", engaged.Event)
	}

	fileURL := uploadE2EAttachment(t, r, patientTok)

	if err := pConn.WriteJSON(consultation.WSMessage{
		Event: "SEND_MESSAGE",
		Data:  map[string]any{"content": "Halo Dokter, demam 2 hari", "message_type": "DOCUMENT", "file_url": fileURL},
	}); err != nil {
		t.Fatalf("write chat json error: %v", err)
	}

	rawChat, chatFrame := waitForE2EChatJSON(t, dConn)
	if bytes.Contains(rawChat, []byte(`"data":"`)) {
		t.Fatalf("expected unencoded JSON object data, got base64 string: %s", string(rawChat))
	}
	if !strings.Contains(string(chatFrame.Data), "Halo Dokter, demam 2 hari") {
		t.Fatalf("expected chat data content on peer, got %s", string(chatFrame.Data))
	}

	if !bytes.Contains(chatFrame.Data, []byte(fileURL)) {
		t.Fatalf("expected uploaded file in chat: %s", chatFrame.Data)
	}

	var savedMsgs int
	_ = env.PGPool.QueryRow(ctx, `SELECT COUNT(*) FROM consultation_messages WHERE consultation_id = $1`, consID).Scan(&savedMsgs)
	if savedMsgs < 1 {
		t.Fatalf("expected persisted consultation message")
	}

	nowScore := float64(time.Now().UTC().Add(-time.Second).Unix())
	_ = env.RedisClient.ZAdd(ctx, consultation.WarningScheduleZSetKey, goredis.Z{Score: nowScore, Member: consID.String()}).Err()
	runner := worker.NewRunner(env.PGPool, env.RedisClient, broker)
	runner.ProcessDueSchedules(ctx, time.Now().UTC())
	warnEnv := waitForE2EWSEvent(t, pConn, "SESSION_WARNING")
	if warnEnv.Event != "SESSION_WARNING" {
		t.Fatalf("expected SESSION_WARNING, got %s", warnEnv.Event)
	}

	_ = env.RedisClient.ZAdd(ctx, consultation.WarningScheduleZSetKey, goredis.Z{Score: nowScore, Member: consID.String()}).Err()
	runner.ProcessDueSchedules(ctx, time.Now().UTC())

	termScore := float64(time.Now().UTC().Add(-time.Second).Unix())
	_ = env.RedisClient.ZAdd(ctx, consultation.TerminationScheduleZSetKey, goredis.Z{Score: termScore, Member: consID.String()}).Err()
	runner.ProcessDueSchedules(ctx, time.Now().UTC())

	waitForNormalWSClosure(t, dConn)

	var endedStatus string
	_ = env.PGPool.QueryRow(ctx, `SELECT status::text FROM consultations WHERE id = $1`, consID).Scan(&endedStatus)
	if endedStatus != "CONSULTATION_ENDED" {
		t.Fatalf("expected CONSULTATION_ENDED after worker termination, got %s", endedStatus)
	}

	sumRec := s.doRequest(http.MethodPost, "/api/v1/consultations/"+consID.String()+"/summary", consultation.FileSummaryRequest{
		MedicalSummary: "Infeksi saluran napas ringan, istirahat cukup.",
	}, doctorTok)
	if sumRec.Code != http.StatusOK {
		t.Fatalf("expected 200 filing medical summary, got %d body=%s", sumRec.Code, sumRec.Body.String())
	}

	var finalStatus string
	_ = env.PGPool.QueryRow(ctx, `SELECT status::text FROM consultations WHERE id = $1`, consID).Scan(&finalStatus)
	if finalStatus != "SUMMARY_FILED" {
		t.Fatalf("expected SUMMARY_FILED, got %s", finalStatus)
	}
}

func uploadE2EAttachment(t *testing.T, router http.Handler, bearer string) string {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "attachment.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte("%PDF-1.4\n%%EOF\n")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/uploads/documents", &body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	request.Header.Set("Authorization", "Bearer "+bearer)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, request)
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload attachment: %d %s", rec.Code, rec.Body.String())
	}
	var result struct{ Data storage.UploadedFile }
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result.Data.URL
}

func issueE2EWSTicket(t *testing.T, s *e2eSuite, consID uuid.UUID, tok string) string {
	t.Helper()
	rec := s.doRequest(http.MethodPost, "/api/v1/consultations/"+consID.String()+"/ws-ticket", nil, tok)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 ws-ticket, got %d body=%s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data consultation.WSTicketResponse `json:"data"`
	}
	_ = json.NewDecoder(rec.Body).Decode(&env)
	return env.Data.Ticket
}

type e2eWSFrame struct {
	Event string          `json:"event"`
	Data  json.RawMessage `json:"data"`
}

func waitForE2EWSEvent(t *testing.T, conn *websocket.Conn, wantEvent string) e2eWSFrame {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(4 * time.Second))
	for i := 0; i < 6; i++ {
		_, msg, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("read ws waiting %s error: %v", wantEvent, err)
		}
		var frame e2eWSFrame
		if err := json.Unmarshal(msg, &frame); err == nil && frame.Event == wantEvent {
			return frame
		}
	}
	t.Fatalf("did not receive event %s", wantEvent)
	return e2eWSFrame{}
}

func waitForE2EChatJSON(t *testing.T, conn *websocket.Conn) ([]byte, e2eWSFrame) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(4 * time.Second))
	for i := 0; i < 6; i++ {
		_, msg, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("read chat ws error: %v", err)
		}
		var frame e2eWSFrame
		if err := json.Unmarshal(msg, &frame); err == nil && frame.Event == "SEND_MESSAGE" {
			return msg, frame
		}
	}
	t.Fatalf("did not receive SEND_MESSAGE frame")
	return nil, e2eWSFrame{}
}

func waitForNormalWSClosure(t *testing.T, conn *websocket.Conn) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(4 * time.Second))
	sawTerminated := false
	warnCount := 0
	for i := 0; i < 8; i++ {
		_, msg, err := conn.ReadMessage()
		if err != nil {
			if websocket.IsCloseError(err, websocket.CloseNormalClosure) && sawTerminated {
				if warnCount > 1 {
					t.Fatalf("expected at most 1 SESSION_WARNING, got %d", warnCount)
				}
				return
			}
			t.Fatalf("expected clean close code 1000 after SESSION_TERMINATED, got err=%v sawTerminated=%v", err, sawTerminated)
		}
		var frame e2eWSFrame
		if json.Unmarshal(msg, &frame) == nil {
			if frame.Event == "SESSION_WARNING" {
				warnCount++
			}
			if frame.Event == "SESSION_TERMINATED" {
				sawTerminated = true
			}
		}
	}
	t.Fatalf("timed out waiting for close frame 1000")
}

func TestB5CheckoutWithoutRelay(t *testing.T) {
	s := setupE2EOrders(t)
	patientToken := s.loginSeededPatient(t)
	start := tomorrowJakartaHour(10)
	doctor := uuid.MustParse("21000000-0000-0000-0000-000000000002")
	if _, err := s.env.PGPool.Exec(t.Context(), `INSERT INTO doctor_schedules (doctor_id,day_of_week,start_time,end_time,max_quota,is_active)
 VALUES ($1,$2,'00:00','23:59',5,true)
 ON CONFLICT (doctor_id,day_of_week,start_time) DO UPDATE SET is_active=true`, doctor, int(start.In(time.FixedZone("Asia/Jakarta", 7*3600)).Weekday())); err != nil {
		t.Fatal(err)
	}
	var orders []uuid.UUID
	for _, tc := range []struct {
		kind, path, idKey string
		body              any
	}{
		{"BOOKING", "/api/v1/bookings", "booking_id", booking.CreateBookingRequest{HealthcareProviderID: uuid.MustParse("31000000-0000-0000-0000-000000000003"), StartTime: start, EndTime: start.Add(time.Hour), ServiceAddress: "Jakarta"}},
		{"CONSULTATION", "/api/v1/consultations", "consultation_id", consultation.CreateConsultationRequest{DoctorID: doctor, ScheduledStart: &start}},
	} {
		rec := s.doRequest(http.MethodPost, tc.path, tc.body, patientToken)
		if rec.Code != http.StatusCreated {
			t.Fatalf("%s without relay: %d %s", tc.kind, rec.Code, rec.Body.String())
		}
		var result struct{ Data map[string]json.RawMessage }
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		var id uuid.UUID
		if err := json.Unmarshal(result.Data[tc.idKey], &id); err != nil {
			t.Fatal(err)
		}
		orders = append(orders, id)
		var details booking.BookingPaymentDetails
		if err := json.Unmarshal(result.Data["payment_details"], &details); err != nil || details.SnapToken == "" {
			t.Fatalf("%s missing token: %v", tc.kind, err)
		}
		var version int64
		if err := s.env.PGPool.QueryRow(t.Context(), `SELECT version FROM payment_orders WHERE order_type=$1 AND order_ref=$2 AND status='PENDING_PAYMENT'`, tc.kind, id).Scan(&version); err != nil || version != 0 {
			t.Fatalf("%s initial version=%d: %v", tc.kind, version, err)
		}
	}
	sagatest.StartRelay(t, s.env)
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		var count int
		err := s.env.PGPool.QueryRow(ctx, `SELECT count(*) FROM payment_orders p JOIN outbox o ON o.aggregate_id=p.order_ref::text AND o.seq=p.version WHERE p.order_ref=ANY($1) AND o.name='order_changed' AND p.version>0 AND p.status='PENDING_PAYMENT'`, orders).Scan(&count)
		return count == 2, err
	})
}
