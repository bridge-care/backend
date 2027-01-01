package payment_test

import (
	"context"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/domain/payment"
	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/platform/ordersaga"
	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/internal/testutil/sagatest"
)

func signMidtransTest(orderID, statusCode, grossAmount, serverKey string) string {
	hash := sha512.Sum512([]byte(orderID + statusCode + grossAmount + serverKey))
	return hex.EncodeToString(hash[:])
}

func seedPendingBookingPayment(ctx context.Context, t *testing.T, env *testutil.TestEnv, startHour int, amount decimal.Decimal, status string) (uuid.UUID, string) {
	t.Helper()
	if err := database.SeedAll(ctx, env.PGPool); err != nil {
		t.Fatalf("seed db error: %v", err)
	}
	patientID := uuid.MustParse("60000000-0000-0000-0000-000000000006")
	providerID := uuid.MustParse("31000000-0000-0000-0000-000000000003")
	loc := time.FixedZone("Asia/Jakarta", 7*3600)
	nowJ := time.Now().In(loc).Add(24 * time.Hour)
	st := time.Date(nowJ.Year(), nowJ.Month(), nowJ.Day(), startHour, 0, 0, 0, loc).UTC()
	en := st.Add(time.Hour)

	bID := uuid.New()
	bCode := "HC-PAY-" + bID.String()[:8]
	orderID := "ORDER-" + bCode

	_, err := env.PGPool.Exec(ctx, `
		INSERT INTO home_care_bookings (
			id, booking_code, patient_id, healthcare_provider_id, booking_period,
			service_address, service_latitude, service_longitude, base_price, total_price, status
		) VALUES ($1, $2, $3, $4, tstzrange($5, $6, '[)'), 'Jakarta', -6.2, 106.8, $7, $7, $8::booking_status_enum)
	`, bID, bCode, patientID, providerID, st, en, amount, status)
	if err != nil {
		t.Fatalf("insert test booking error: %v", err)
	}

	_, err = env.PGPool.Exec(ctx, `
		INSERT INTO payments (id, order_id, booking_id, gross_amount, currency, transaction_status, expiry_time, patient_id)
		VALUES ($1, $2, $3, $4, 'IDR', 'PENDING', $5, $6)
	`, uuid.New(), orderID, bID, amount, time.Now().UTC().Add(15*time.Minute), patientID)
	if err != nil {
		t.Fatalf("insert test payment error: %v", err)
	}
	sagatest.PublishFixture(t, env, ordersaga.Booking, bID)
	return bID, orderID
}

func TestWebhookFailClosedWhenServerKeyEmpty(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	ctx := context.Background()
	_, orderID := seedPendingBookingPayment(ctx, t, env, 9, decimal.NewFromInt(200000), "PENDING_PAYMENT")

	svc := payment.NewService(payment.NewRepository(env.PGPool), &config.Config{MidtransServerKey: ""}, env.RedisClient)
	_, err := svc.ProcessWebhook(ctx, &payment.MidtransWebhookPayload{
		OrderID:           orderID,
		StatusCode:        "200",
		GrossAmount:       "200000.00",
		TransactionStatus: "settlement",
		SignatureKey:      "anything",
	})
	if !errors.Is(err, payment.ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature when server key is empty, got %v", err)
	}
}

func TestWebhookUnknownOrderAndAmountMismatch(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	ctx := context.Background()
	const serverKey = "midtrans-test-key"
	_, orderID := seedPendingBookingPayment(ctx, t, env, 10, decimal.NewFromInt(200000), "PENDING_PAYMENT")
	svc := payment.NewService(payment.NewRepository(env.PGPool), &config.Config{MidtransServerKey: serverKey}, env.RedisClient)

	unknownOrder := "ORDER-UNKNOWN-404"
	_, err := svc.ProcessWebhook(ctx, &payment.MidtransWebhookPayload{
		OrderID:           unknownOrder,
		StatusCode:        "200",
		GrossAmount:       "200000.00",
		TransactionStatus: "settlement",
		SignatureKey:      signMidtransTest(unknownOrder, "200", "200000.00", serverKey),
	})
	if !errors.Is(err, payment.ErrPaymentNotFound) {
		t.Fatalf("expected ErrPaymentNotFound for unknown order, got %v", err)
	}

	_, err = svc.ProcessWebhook(ctx, &payment.MidtransWebhookPayload{
		OrderID:           orderID,
		StatusCode:        "200",
		GrossAmount:       "150000.00",
		TransactionStatus: "settlement",
		SignatureKey:      signMidtransTest(orderID, "200", "150000.00", serverKey),
	})
	if !errors.Is(err, payment.ErrGrossAmountMismatch) {
		t.Fatalf("expected ErrGrossAmountMismatch, got %v", err)
	}
}

func TestWebhookSettlementIdempotentAndMultiBucketRelease(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	sagatest.StartRelay(t, env)
	ctx := context.Background()
	const serverKey = "midtrans-test-key"
	bID, orderID := seedPendingBookingPayment(ctx, t, env, 11, decimal.NewFromInt(200000), "PENDING_PAYMENT")
	providerID := uuid.MustParse("31000000-0000-0000-0000-000000000003")

	var st time.Time
	_ = env.PGPool.QueryRow(ctx, "SELECT lower(booking_period) FROM home_care_bookings WHERE id = $1", bID).Scan(&st)
	slotKey := "lock:slot:" + providerID.String() + ":" + decimal.NewFromInt(st.UTC().Unix()).String()
	_ = env.RedisClient.Set(ctx, slotKey, bID.String(), 15*time.Minute).Err()

	svc := payment.NewService(payment.NewRepository(env.PGPool), &config.Config{MidtransServerKey: serverKey}, env.RedisClient)
	payload := &payment.MidtransWebhookPayload{
		OrderID:           orderID,
		StatusCode:        "200",
		GrossAmount:       "200000.00",
		PaymentType:       "qris",
		TransactionStatus: "settlement",
		SignatureKey:      signMidtransTest(orderID, "200", "200000.00", serverKey),
	}

	res1, err := svc.ProcessWebhook(ctx, payload)
	if err != nil || res1.Action != "SETTLEMENT_RECORDED" || res1.Status != "SETTLEMENT" {
		t.Fatalf("expected MUTATION_APPLIED, got %+v err=%v", res1, err)
	}
	sagatest.WaitStatus(t, env, "BOOKING", bID, "CONFIRMED")
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		exists, err := env.RedisClient.Exists(ctx, slotKey).Result()
		return exists == 0, err
	})

	res2, err := svc.ProcessWebhook(ctx, payload)
	if err != nil || res2.Action != "NOOP_DUPLICATE_EVENT_IGNORED" {
		t.Fatalf("expected idempotent NOOP, got %+v err=%v", res2, err)
	}
}

func TestWebhookLateExpiredTriggersRequiresRefundCreditLedger(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	sagatest.StartRelay(t, env)
	ctx := context.Background()
	const serverKey = "midtrans-test-key"
	bID, orderID := seedPendingBookingPayment(ctx, t, env, 13, decimal.NewFromInt(250000), "EXPIRED")
	svc := payment.NewService(payment.NewRepository(env.PGPool), &config.Config{MidtransServerKey: serverKey}, env.RedisClient)

	res, err := svc.ProcessWebhook(ctx, &payment.MidtransWebhookPayload{
		OrderID:           orderID,
		StatusCode:        "200",
		GrossAmount:       "250000.00",
		PaymentType:       "bank_transfer",
		TransactionStatus: "settlement",
		SignatureKey:      signMidtransTest(orderID, "200", "250000.00", serverKey),
	})
	if err != nil || res.Action != "SETTLEMENT_RECORDED" || res.Status != "SETTLEMENT" {
		t.Fatalf("expected MUTATION_REQUIRES_REFUND, got %+v err=%v", res, err)
	}

	sagatest.WaitStatus(t, env, "BOOKING", bID, "REQUIRES_REFUND")
	var status, reason, entryType string
	var balance decimal.Decimal
	_ = env.PGPool.QueryRow(ctx, "SELECT status::text FROM home_care_bookings WHERE id = $1", bID).Scan(&status)
	_ = env.PGPool.QueryRow(ctx, "SELECT entry_type::text, reason_code, balance_after FROM financial_ledger_entries WHERE order_id = $1", orderID).Scan(&entryType, &reason, &balance)
	if status != "REQUIRES_REFUND" || entryType != "CREDIT" || reason != "PAYMENT_SETTLEMENT" || !balance.Equal(decimal.NewFromInt(250000)) {
		t.Fatalf("unexpected compensation state status=%s entry=%s reason=%s balance=%s", status, entryType, reason, balance)
	}
}

func TestCreateSnapAndExpireCancelDenyWebhooks(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	sagatest.StartRelay(t, env)
	ctx := context.Background()
	const serverKey = "midtrans-test-key"
	bID, orderID := seedPendingBookingPayment(ctx, t, env, 15, decimal.NewFromInt(200000), "PENDING_PAYMENT")
	svc := payment.NewService(payment.NewRepository(env.PGPool), &config.Config{MidtransServerKey: serverKey}, env.RedisClient)

	expireRes, err := svc.ProcessWebhook(ctx, &payment.MidtransWebhookPayload{
		OrderID: orderID, StatusCode: "407", GrossAmount: "200000.00", TransactionStatus: "expire",
		SignatureKey: signMidtransTest(orderID, "407", "200000.00", serverKey),
	})
	if err != nil || expireRes.Status != "EXPIRE" {
		t.Fatalf("expected EXPIRE status, got %+v err=%v", expireRes, err)
	}
	sagatest.WaitStatus(t, env, "BOOKING", bID, "EXPIRED")
	var bookingStatus string
	_ = env.PGPool.QueryRow(ctx, "SELECT status::text FROM home_care_bookings WHERE id = $1", bID).Scan(&bookingStatus)
	if bookingStatus != "EXPIRED" {
		t.Fatalf("expected booking status EXPIRED, got %s", bookingStatus)
	}

	b2ID, order2 := seedPendingBookingPayment(ctx, t, env, 16, decimal.NewFromInt(200000), "PENDING_PAYMENT")
	_, _ = env.PGPool.Exec(ctx, "DELETE FROM payments WHERE order_id = $1", order2)
	devSvc := payment.NewService(payment.NewRepository(env.PGPool), &config.Config{AppEnv: "development"}, env.RedisClient)
	if _, err := devSvc.CreateSnapTransaction(ctx, &payment.CreateSnapTokenRequest{OrderID: ""}); !errors.Is(err, payment.ErrValidation) {
		t.Fatalf("expected ErrValidation for invalid snap request, got %v", err)
	}
	snapResp, err := devSvc.CreateSnapTransaction(ctx, &payment.CreateSnapTokenRequest{
		OrderID: order2, BookingID: &b2ID, PatientID: uuid.MustParse("60000000-0000-0000-0000-000000000006"), GrossAmount: decimal.NewFromInt(200000),
	})
	if err != nil || snapResp.Token == "" {
		t.Fatalf("expected dev snap token, got %+v err=%v", snapResp, err)
	}

	cancelRes, err := svc.ProcessWebhook(ctx, &payment.MidtransWebhookPayload{
		OrderID: order2, StatusCode: "202", GrossAmount: "200000.00", TransactionStatus: "deny",
		SignatureKey: signMidtransTest(order2, "202", "200000.00", serverKey),
	})
	if err != nil || cancelRes.Status != "DENY" {
		t.Fatalf("expected DENY webhook status, got %+v err=%v", cancelRes, err)
	}
}

func TestWebhookConsultationAndAmbulanceTargets(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	sagatest.StartRelay(t, env)
	ctx := context.Background()
	if err := database.SeedAll(ctx, env.PGPool); err != nil {
		t.Fatalf("seed db error: %v", err)
	}
	const serverKey = "midtrans-test-key"
	svc := payment.NewService(payment.NewRepository(env.PGPool), &config.Config{MidtransServerKey: serverKey}, env.RedisClient)
	svc.SetAuditLogger(audit.NewAuditService(env.PGPool))

	patientID := uuid.MustParse("60000000-0000-0000-0000-000000000006")
	docProvID := uuid.MustParse("21000000-0000-0000-0000-000000000002")
	cID, cOrder := uuid.New(), "ORDER-TC-01"
	_, err := env.PGPool.Exec(ctx, "INSERT INTO consultations (id, consultation_code, patient_id, doctor_id, price, status) VALUES ($1, 'TC-01', $2, $3, 150000, 'PENDING_PAYMENT')", cID, patientID, docProvID)
	if err != nil {
		t.Fatalf("insert consultation error: %v", err)
	}
	_, err = env.PGPool.Exec(ctx, "INSERT INTO payments (id, order_id, consultation_id, gross_amount, currency, transaction_status, expiry_time) VALUES ($1, $2, $3, 150000, 'IDR', 'PENDING', NOW() + interval '15m')", uuid.New(), cOrder, cID)
	if err != nil {
		t.Fatalf("insert consultation payment error: %v", err)
	}

	res, err := svc.ProcessWebhook(ctx, &payment.MidtransWebhookPayload{
		OrderID: cOrder, StatusCode: "200", GrossAmount: "150000.00", TransactionStatus: "capture", FraudStatus: "accept",
		SignatureKey: signMidtransTest(cOrder, "200", "150000.00", serverKey),
	})
	if err != nil || res.Action != "SETTLEMENT_RECORDED" {
		t.Fatalf("expected consultation confirmed, got %+v err=%v", res, err)
	}

	dupSettle, err := svc.ProcessWebhook(ctx, &payment.MidtransWebhookPayload{
		OrderID: cOrder, StatusCode: "200", GrossAmount: "150000.00", TransactionStatus: "Settlement",
		SignatureKey: signMidtransTest(cOrder, "200", "150000.00", serverKey),
	})
	if err != nil || dupSettle.Action != "NOOP_DUPLICATE_EVENT_IGNORED" {
		t.Fatalf("expected capture->settlement ignored without REQUIRES_REFUND, got %+v err=%v", dupSettle, err)
	}
	sagatest.WaitStatus(t, env, "CONSULTATION", cID, "PAID_WAITING_DOCTOR")
	var cStatus string
	var cLedger int
	_ = env.PGPool.QueryRow(ctx, "SELECT status::text FROM consultations WHERE id = $1", cID).Scan(&cStatus)
	_ = env.PGPool.QueryRow(ctx, "SELECT COUNT(*) FROM financial_ledger_entries WHERE order_id = $1", cOrder).Scan(&cLedger)
	if cStatus != "PAID_WAITING_DOCTOR" || cLedger != 1 {
		t.Fatalf("expected consultation unchanged with 1 credit ledger entry, status=%s ledger=%d", cStatus, cLedger)
	}

	expireLate, err := svc.ProcessWebhook(ctx, &payment.MidtransWebhookPayload{
		OrderID: cOrder, StatusCode: "407", GrossAmount: "150000.00", TransactionStatus: "expire",
		SignatureKey: signMidtransTest(cOrder, "407", "150000.00", serverKey),
	})
	if err != nil || expireLate.Action != "NOOP_DUPLICATE_EVENT_IGNORED" {
		t.Fatalf("expected late expire ignored after settlement, got %+v err=%v", expireLate, err)
	}

	aID, aOrder := uuid.New(), "ORDER-AMB-01"
	_, err = env.PGPool.Exec(ctx, "INSERT INTO ambulance_requests (id, request_code, patient_id, pickup_address, pickup_latitude, pickup_longitude, status, total_fare) VALUES ($1, 'AMB-01', $2, 'Jakarta', -6.2, 106.8, 'SEARCHING_FLEET', 250000)", aID, patientID)
	if err != nil {
		t.Fatalf("insert ambulance request error: %v", err)
	}
	_, _ = env.PGPool.Exec(ctx, "INSERT INTO payments (id, order_id, ambulance_request_id, gross_amount, currency, transaction_status, expiry_time) VALUES ($1, $2, $3, 250000, 'IDR', 'PENDING', NOW() + interval '15m')", uuid.New(), aOrder, aID)
	resAmb, err := svc.ProcessWebhook(ctx, &payment.MidtransWebhookPayload{
		OrderID: aOrder, StatusCode: "200", GrossAmount: "250000.00", TransactionStatus: "cancel",
		SignatureKey: signMidtransTest(aOrder, "200", "250000.00", serverKey),
	})
	if err != nil || resAmb.Status != "CANCEL" {
		t.Fatalf("expected CANCEL ambulance webhook, got %+v err=%v", resAmb, err)
	}
}

func TestGatewayProductionErrorAndRemainingStatuses(t *testing.T) {
	gw := payment.NewMidtransSnapGateway(&config.Config{AppEnv: "production", MidtransServerKey: ""})
	if _, err := gw.CreateTransaction(context.Background(), &payment.CreateSnapTokenRequest{OrderID: "ORDER-1"}); !errors.Is(err, payment.ErrGatewayNotConfigured) {
		t.Fatalf("expected ErrGatewayNotConfigured in production with empty key, got %v", err)
	}
	devGW := payment.NewMidtransSnapGateway(&config.Config{AppEnv: "development", MidtransServerKey: ""})
	if devResp, err := devGW.CreateTransaction(context.Background(), &payment.CreateSnapTokenRequest{OrderID: "ORDER-DEV-1"}); err != nil || devResp.Token == "" {
		t.Fatalf("expected dev fallback snap response, got %+v err=%v", devResp, err)
	}

	env := testutil.SetupTestEnv(t)
	ctx := context.Background()
	const serverKey = "midtrans-test-key"
	_, orderID := seedPendingBookingPayment(ctx, t, env, 12, decimal.NewFromInt(200000), "PENDING_PAYMENT")
	svc := payment.NewService(payment.NewRepository(env.PGPool), &config.Config{MidtransServerKey: serverKey}, env.RedisClient)

	for _, status := range []string{"pending", "unknown_status", "refund"} {
		res, err := svc.ProcessWebhook(ctx, &payment.MidtransWebhookPayload{
			OrderID: orderID, StatusCode: "200", GrossAmount: "200000.00", TransactionStatus: status,
			SignatureKey: signMidtransTest(orderID, "200", "200000.00", serverKey),
		})
		if err != nil || res.Action != "STATUS_UPDATED" {
			t.Fatalf("expected STATUS_UPDATED for %s, got %+v err=%v", status, res, err)
		}
	}
	ignoredAfterRefund, err := svc.ProcessWebhook(ctx, &payment.MidtransWebhookPayload{
		OrderID: orderID, StatusCode: "200", GrossAmount: "200000.00", TransactionStatus: "chargeback",
		SignatureKey: signMidtransTest(orderID, "200", "200000.00", serverKey),
	})
	if err != nil || ignoredAfterRefund.Action != "NOOP_DUPLICATE_EVENT_IGNORED" || ignoredAfterRefund.Status != "REFUND" {
		t.Fatalf("expected chargeback ignored after REFUND, got %+v err=%v", ignoredAfterRefund, err)
	}

	_, chargebackOrder := seedPendingBookingPayment(ctx, t, env, 13, decimal.NewFromInt(200000), "PENDING_PAYMENT")
	cbRes, err := svc.ProcessWebhook(ctx, &payment.MidtransWebhookPayload{
		OrderID: chargebackOrder, StatusCode: "200", GrossAmount: "200000.00", TransactionStatus: "chargeback",
		SignatureKey: signMidtransTest(chargebackOrder, "200", "200000.00", serverKey),
	})
	if err != nil || cbRes.Action != "STATUS_UPDATED" || cbRes.Status != "CHARGEBACK" {
		t.Fatalf("expected STATUS_UPDATED CHARGEBACK, got %+v err=%v", cbRes, err)
	}
	ignoredAfterCB, err := svc.ProcessWebhook(ctx, &payment.MidtransWebhookPayload{
		OrderID: chargebackOrder, StatusCode: "200", GrossAmount: "200000.00", TransactionStatus: "unknown_status",
		SignatureKey: signMidtransTest(chargebackOrder, "200", "200000.00", serverKey),
	})
	if err != nil || ignoredAfterCB.Action != "NOOP_DUPLICATE_EVENT_IGNORED" || ignoredAfterCB.Status != "CHARGEBACK" {
		t.Fatalf("expected unknown_status ignored after CHARGEBACK, got %+v err=%v", ignoredAfterCB, err)
	}
}

func TestConsultationLateRefundAndAmbulanceSuccess(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	sagatest.StartRelay(t, env)
	ctx := context.Background()
	if err := database.SeedAll(ctx, env.PGPool); err != nil {
		t.Fatalf("seed db error: %v", err)
	}
	const serverKey = "midtrans-test-key"
	svc := payment.NewService(payment.NewRepository(env.PGPool), &config.Config{MidtransServerKey: serverKey}, env.RedisClient)
	svc.SetAuditLogger(audit.NewAuditService(env.PGPool))

	cID, cOrder := uuid.New(), "ORDER-TC-LATE"
	patientID := uuid.MustParse("60000000-0000-0000-0000-000000000006")
	docProvID := uuid.MustParse("21000000-0000-0000-0000-000000000002")
	_, _ = env.PGPool.Exec(ctx, "INSERT INTO consultations (id, consultation_code, patient_id, doctor_id, price, status) VALUES ($1, 'TC-LATE', $2, $3, 150000, 'EXPIRED')", cID, patientID, docProvID)
	_, _ = env.PGPool.Exec(ctx, "INSERT INTO payments (id, order_id, consultation_id, gross_amount, currency, transaction_status, expiry_time) VALUES ($1, $2, $3, 150000, 'IDR', 'PENDING', NOW() + interval '15m')", uuid.New(), cOrder, cID)
	lateRes, err := svc.ProcessWebhook(ctx, &payment.MidtransWebhookPayload{
		OrderID: cOrder, StatusCode: "200", GrossAmount: "150000.00", TransactionStatus: "settlement",
		SignatureKey: signMidtransTest(cOrder, "200", "150000.00", serverKey),
	})
	if err != nil || lateRes.Status != "SETTLEMENT" {
		t.Fatalf("expected REQUIRES_REFUND for expired consultation settlement, got %+v err=%v", lateRes, err)
	}

	aID, aOrder := uuid.New(), "ORDER-AMB-OK"
	_, _ = env.PGPool.Exec(ctx, "INSERT INTO ambulance_requests (id, request_code, patient_id, pickup_address, pickup_latitude, pickup_longitude, status, total_fare) VALUES ($1, 'AMB-OK', $2, 'Jakarta', -6.2, 106.8, 'ARRIVED_HOSPITAL', 250000)", aID, patientID)
	_, _ = env.PGPool.Exec(ctx, "INSERT INTO payments (id, order_id, ambulance_request_id, gross_amount, currency, transaction_status, expiry_time) VALUES ($1, $2, $3, 250000, 'IDR', 'PENDING', NOW() + interval '15m')", uuid.New(), aOrder, aID)
	if res, err := svc.ProcessWebhook(ctx, &payment.MidtransWebhookPayload{
		OrderID: aOrder, StatusCode: "200", GrossAmount: "250000.00", TransactionStatus: "settlement",
		SignatureKey: signMidtransTest(aOrder, "200", "250000.00", serverKey),
	}); err != nil || res.Action != "SETTLEMENT_RECORDED" {
		t.Fatalf("expected ambulance completion, got %+v err=%v", res, err)
	}
	sagatest.WaitStatus(t, env, "AMBULANCE", aID, "COMPLETED")
	sagatest.WaitStatus(t, env, "CONSULTATION", cID, "REQUIRES_REFUND")
	var ambStatus string
	_ = env.PGPool.QueryRow(ctx, "SELECT status::text FROM ambulance_requests WHERE id = $1", aID).Scan(&ambStatus)
	if ambStatus != "COMPLETED" {
		t.Fatalf("expected ambulance request status COMPLETED after post-service settlement, got %s", ambStatus)
	}

	repo := payment.NewRepository(env.PGPool)
	tx, err := repo.BeginTx(ctx)
	if err != nil {
		t.Fatalf("begin tx error: %v", err)
	}
	if err := repo.AppendChainedLedgerTx(ctx, tx, nil, "ORD-DEB", "DEBIT", decimal.NewFromInt(50000), "MANUAL_REFUND", "Debit check"); err != nil {
		t.Fatalf("append debit ledger error: %v", err)
	}
	_ = tx.Commit(ctx)
}

func TestWebhookFraudChallengeDenyCurrencyAndTargetMismatch(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	sagatest.StartRelay(t, env)
	ctx := context.Background()
	const serverKey = "midtrans-test-key"
	bID, orderID := seedPendingBookingPayment(ctx, t, env, 11, decimal.NewFromInt(200000), "PENDING_PAYMENT")
	svc := payment.NewService(payment.NewRepository(env.PGPool), &config.Config{MidtransServerKey: serverKey}, env.RedisClient)

	currRes, currErr := svc.ProcessWebhook(ctx, &payment.MidtransWebhookPayload{
		OrderID: orderID, StatusCode: "200", GrossAmount: "200000.00", Currency: "USD", TransactionStatus: "settlement",
		SignatureKey: signMidtransTest(orderID, "200", "200000.00", serverKey),
	})
	if !errors.Is(currErr, payment.ErrValidation) || currRes != nil {
		t.Fatalf("expected currency mismatch validation error, got res=%+v err=%v", currRes, currErr)
	}

	chalRes, err := svc.ProcessWebhook(ctx, &payment.MidtransWebhookPayload{
		OrderID: orderID, StatusCode: "201", GrossAmount: "200000.00", TransactionStatus: "capture", FraudStatus: "challenge",
		SignatureKey: signMidtransTest(orderID, "201", "200000.00", serverKey),
	})
	if err != nil || chalRes.Status != "PENDING" {
		t.Fatalf("expected challenge capture kept PENDING, got %+v err=%v", chalRes, err)
	}

	_, _ = env.PGPool.Exec(ctx, "UPDATE home_care_bookings SET total_price = 250000 WHERE id = $1", bID)
	_, mismatchErr := svc.ProcessWebhook(ctx, &payment.MidtransWebhookPayload{
		OrderID: orderID, StatusCode: "200", GrossAmount: "200000.00", TransactionStatus: "settlement",
		SignatureKey: signMidtransTest(orderID, "200", "200000.00", serverKey),
	})
	if mismatchErr != nil {
		t.Fatalf("expected payment settlement before order detects mismatched amount, got %v", mismatchErr)
	}
	sagatest.WaitStatus(t, env, "BOOKING", bID, "REQUIRES_REFUND")
	var reason string
	if err := env.PGPool.QueryRow(ctx, `SELECT refund_reason FROM home_care_bookings WHERE id = $1`, bID).Scan(&reason); err != nil || reason != "AMOUNT_MISMATCH" {
		t.Fatalf("expected amount mismatch refund, got %q: %v", reason, err)
	}
}
