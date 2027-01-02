package e2e_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	paymentcontract "github.com/bridge-care/backend/internal/contracts/payment"
	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/internal/testutil/sagatest"
	"github.com/bridge-care/backend/services/booking"
	"github.com/bridge-care/backend/services/payment"
)

var sagaPatient = uuid.MustParse("60000000-0000-0000-0000-000000000006")
var sagaProvider = uuid.MustParse("31000000-0000-0000-0000-000000000003")

func TestSagaResumesAfterWebhookCommitAndRestoresLostReply(t *testing.T) {
	s := setupE2EOrders(t)
	ctx := t.Context()
	start := tomorrowJakartaHour(10)
	amount := decimal.NewFromInt(200000)
	id, orderID := insertE2EBookingPayment(ctx, t, s.env, sagaPatient, sagaProvider, start, start.Add(time.Hour), amount, "PENDING_PAYMENT")
	deliverSettlement(t, s, orderID, amount)
	var status string
	if err := s.env.PGPool.QueryRow(ctx, `SELECT status::text FROM home_care_bookings WHERE id = $1`, id).Scan(&status); err != nil || status != "PENDING_PAYMENT" {
		t.Fatalf("order must remain pending without relay: %q %v", status, err)
	}
	assertLedger(t, s.env, 1, amount)
	dir := testutil.MigrationsDir()
	if err := database.RollbackMigration(ctx, s.env.PGPool, dir, 2); err != nil {
		t.Fatal(err)
	}
	if err := database.RunMigrations(ctx, s.env.PGPool, os.DirFS(dir)); err != nil {
		t.Fatal(err)
	}
	var pending bool
	if err := s.env.PGPool.QueryRow(ctx, `SELECT paid_at IS NULL FROM home_care_bookings WHERE id = $1`, id).Scan(&pending); err != nil || !pending {
		t.Fatalf("migration consumed pending settlement: %v", err)
	}
	stop, err := sagatest.Start(ctx, s.env)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	sagatest.WaitStatus(t, s.env, "BOOKING", id, "CONFIRMED")
	stop()

	if _, err := s.env.PGPool.Exec(ctx, `UPDATE payment_orders SET paid_at = NULL WHERE order_type = 'BOOKING' AND order_ref = $1`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.env.PGPool.Exec(ctx, `UPDATE payments SET settlement_announced_at = now() - interval '3 minutes' WHERE order_id = $1`, orderID); err != nil {
		t.Fatal(err)
	}
	payRepo := payment.NewRepository(s.env.PGPool)
	for range 2 {
		if err := payRepo.ReannounceSettlements(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var sent, reannounced int
	if err := s.env.PGPool.QueryRow(ctx, `
		SELECT count(*), count(*) FILTER (WHERE payload @> '{"reannounced":true}')
		FROM outbox WHERE aggregate_id = $1 AND name = 'settled'
	`, orderID).Scan(&sent, &reannounced); err != nil || sent != 2 || reannounced != 1 {
		t.Fatalf("expected 2 settlement events with 1 reannounced, got %d with %d reannounced: %v", sent, reannounced, err)
	}
	sagatest.StartRelay(t, s.env)
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		var ready bool
		err := s.env.PGPool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM payment_orders WHERE order_type = 'BOOKING' AND order_ref = $1 AND status = 'CONFIRMED' AND paid_at IS NOT NULL)`, id).Scan(&ready)
		return ready, err
	})
	assertLedger(t, s.env, 1, amount)
	assertOrderPayloadFields(t, s.env, id)
	if err := s.env.PGPool.QueryRow(ctx, `SELECT status::text FROM home_care_bookings WHERE id = $1 AND paid_at IS NOT NULL`, id).Scan(&status); err != nil || status != "CONFIRMED" {
		t.Fatalf("duplicate settlement changed order state: %q %v", status, err)
	}
}

func TestSagaRefundBeforeReplyAndConcurrentAmbulanceRefunds(t *testing.T) {
	s := setupE2EOrders(t)
	ctx := t.Context()
	id, orderID := uuid.New(), "ORDER-AMB-REFUND"
	amount := decimal.NewFromInt(180000)
	if _, err := s.env.PGPool.Exec(ctx, `
		INSERT INTO ambulance_requests (id, request_code, patient_id, pickup_address, pickup_latitude, pickup_longitude, status, total_fare)
		VALUES ($1, 'AMB-REFUND', $2, 'Jakarta', -6.2, 106.8, 'CANCELLED', $3)
	`, id, sagaPatient, amount); err != nil {
		t.Fatal(err)
	}
	if _, err := s.env.PGPool.Exec(ctx, `INSERT INTO payments (order_id, ambulance_request_id, patient_id, gross_amount, expiry_time) VALUES ($1, $2, $3, $4, now())`, orderID, id, sagaPatient, amount); err != nil {
		t.Fatal(err)
	}
	deliverSettlement(t, s, orderID, amount)
	pay := payment.NewService(payment.NewRepository(s.env.PGPool), &config.Config{}, s.env.RedisClient)
	if _, err := pay.Refund(ctx, orderID, "manual"); !errors.Is(err, payment.ErrRefundNotEligible) {
		t.Fatalf("refund before saga reply should fail: %v", err)
	}
	sagatest.StartRelay(t, s.env)
	sagatest.WaitStatus(t, s.env, "AMBULANCE", id, "REQUIRES_REFUND")
	var wg sync.WaitGroup
	outcomes := make(chan error, 2)
	for range 2 {
		wg.Go(func() {
			_, err := pay.Refund(ctx, orderID, "manual")
			outcomes <- err
		})
	}
	wg.Wait()
	close(outcomes)
	wins := 0
	for err := range outcomes {
		if err == nil {
			wins++
		} else if !errors.Is(err, payment.ErrRefundNotEligible) {
			t.Fatal(err)
		}
	}
	if wins != 1 {
		t.Fatalf("expected one refund, got %d", wins)
	}
	sagatest.WaitStatus(t, s.env, "AMBULANCE", id, "REFUNDED")
	assertLedger(t, s.env, 2, decimal.Zero)
}

type unavailableSnap struct{}

func (unavailableSnap) CreateTransaction(context.Context, *paymentcontract.CreateSnapTokenRequest) (*paymentcontract.CreateSnapTokenResponse, error) {
	return nil, errors.New("gateway offline")
}

func TestBookingCancelsAndClosesUnissuedPaymentOnGatewayFailure(t *testing.T) {
	s := setupE2EOrders(t, unavailableSnap{})
	sagatest.StartRelay(t, s.env)
	start := tomorrowJakartaHour(13)
	rec := s.doRequest(http.MethodPost, "/api/v1/bookings", booking.CreateBookingRequest{
		HealthcareProviderID: sagaProvider, StartTime: start, EndTime: start.Add(time.Hour), ServiceAddress: "Jakarta",
	}, s.loginSeededPatient(t))
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"code":"SERVICE_UNAVAILABLE"`) {
		t.Fatalf("expected booking gateway failure to return 503: %d %s", rec.Code, rec.Body)
	}
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		var closed bool
		err := s.env.PGPool.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM home_care_bookings b JOIN payments p ON p.booking_id = b.id
			WHERE b.status = 'CANCELLED' AND p.transaction_status = 'CANCEL' AND p.payment_token IS NULL)
		`).Scan(&closed)
		return closed, err
	})
	keys := booking.SlotLockKeys(sagaProvider, start, start.Add(time.Hour))
	if held, err := s.env.RedisClient.Exists(t.Context(), keys...).Result(); err != nil || held != 0 {
		t.Fatalf("slot still held after failed payment: %d %v", held, err)
	}
}

func deliverSettlement(t *testing.T, s *e2eSuite, orderID string, amount decimal.Decimal) {
	t.Helper()
	if rec := s.doRequest(http.MethodPost, "/api/v1/payments/webhooks/midtrans", buildSignedHook(orderID, amount, s.serverKey), ""); rec.Code != http.StatusOK {
		t.Fatalf("settle %s: %d %s", orderID, rec.Code, rec.Body)
	}
}

func assertLedger(t *testing.T, env *testutil.TestEnv, wantCount int, wantBalance decimal.Decimal) {
	t.Helper()
	var count int
	var sum, latest decimal.Decimal
	if err := env.PGPool.QueryRow(t.Context(), `
		SELECT count(*), COALESCE(SUM(CASE WHEN entry_type = 'CREDIT' THEN amount ELSE -amount END), 0),
		COALESCE((SELECT balance_after FROM financial_ledger_entries ORDER BY created_at DESC, id DESC LIMIT 1), 0)
		FROM financial_ledger_entries
	`).Scan(&count, &sum, &latest); err != nil || count != wantCount || !sum.Equal(wantBalance) || !latest.Equal(sum) {
		t.Fatalf("ledger count=%d sum=%s balance=%s: %v", count, sum, latest, err)
	}
}

func assertOrderPayloadFields(t *testing.T, env *testutil.TestEnv, ref uuid.UUID) {
	t.Helper()
	var raw []byte
	if err := env.PGPool.QueryRow(t.Context(), `SELECT payload FROM outbox WHERE name = 'order_changed' AND aggregate_id = $1 ORDER BY seq DESC LIMIT 1`, ref.String()).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var data map[string]json.RawMessage
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"order_ref", "order_type", "patient_id", "status", "amount", "refund_reason", "paid_at", "order_code"} {
		if _, ok := data[field]; !ok {
			t.Errorf("missing snapshot field %s", field)
		}
		delete(data, field)
	}
	var snapshotOnly bool
	if err := json.Unmarshal(data["snapshot_only"], &snapshotOnly); err != nil || !snapshotOnly {
		t.Errorf("want replay payload snapshot_only=true, got %s: %v", data["snapshot_only"], err)
	}
	delete(data, "snapshot_only")
	if len(data) != 0 {
		t.Errorf("unexpected fields in snapshot: %v", data)
	}
}

func TestSagaReannouncesForTerminalUnpaidOrders(t *testing.T) {
	s := setupE2EOrders(t)
	ctx := t.Context()
	start := tomorrowJakartaHour(10)
	amount := decimal.NewFromInt(200000)
	statuses := []string{"EXPIRED", "CANCELLED"}
	var orderRefs []uuid.UUID
	for i, status := range statuses {
		from := start.Add(time.Duration(i) * time.Hour)
		id, order := insertE2EBookingPayment(ctx, t, s.env, sagaPatient, sagaProvider, from, from.Add(time.Hour), amount, status)
		orderRefs = append(orderRefs, id)
		deliverSettlement(t, s, order, amount)
		if _, err := s.env.PGPool.Exec(ctx, `INSERT INTO payment_orders (order_type, order_ref, patient_id, status, amount) VALUES ('BOOKING', $1, $2, $3, $4)`, id, sagaPatient, status, amount); err != nil {
			t.Fatal(err)
		}
		if _, err := s.env.PGPool.Exec(ctx, `DELETE FROM outbox WHERE aggregate_id = $1 AND name = 'settled'`, order); err != nil {
			t.Fatal(err)
		}
		gatewayStatus := "SETTLEMENT"
		if status == "CANCELLED" {
			gatewayStatus = "CAPTURE"
		}
		if _, err := s.env.PGPool.Exec(ctx, `UPDATE payments SET transaction_status = $2, settlement_announced_at = now() - interval '3 minutes' WHERE order_id = $1`, order, gatewayStatus); err != nil {
			t.Fatal(err)
		}
		repo := payment.NewRepository(s.env.PGPool)
		if err := repo.ReannounceSettlements(ctx); err != nil {
			t.Fatal(err)
		}
		var count int
		if err := s.env.PGPool.QueryRow(ctx, `SELECT count(*) FROM outbox WHERE aggregate_id = $1 AND name = 'settled'`, order).Scan(&count); err != nil || count != 1 {
			t.Errorf("%s/%s: expected one replacement settlement, got %d: %v", status, gatewayStatus, count, err)
		}
	}
	if t.Failed() {
		return
	}
	stop, err := sagatest.Start(ctx, s.env)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	waitForRefundCopies := func() {
		testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
			var count int
			err := s.env.PGPool.QueryRow(ctx, `SELECT count(*) FROM payment_orders WHERE status = 'REQUIRES_REFUND' AND paid_at IS NOT NULL`).Scan(&count)
			return count == 2, err
		})
	}
	waitForRefundCopies()
	stop()
	for i, id := range orderRefs {
		if _, err := s.env.PGPool.Exec(ctx, `UPDATE payment_orders SET status = $2, paid_at = NULL WHERE order_ref = $1`, id, statuses[i]); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.env.PGPool.Exec(ctx, `UPDATE payments SET settlement_announced_at = now() - interval '5 minutes'`); err != nil {
		t.Fatal(err)
	}
	if err := payment.NewRepository(s.env.PGPool).ReannounceSettlements(ctx); err != nil {
		t.Fatal(err)
	}
	sagatest.StartRelay(t, s.env)
	waitForRefundCopies()
	if _, err := s.env.PGPool.Exec(ctx, `UPDATE payment_orders SET status = 'CANCELLED'; UPDATE payments SET settlement_announced_at = now() - interval '5 minutes'`); err != nil {
		t.Fatal(err)
	}
	if err := payment.NewRepository(s.env.PGPool).ReannounceSettlements(ctx); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := s.env.PGPool.QueryRow(ctx, `SELECT count(*) FROM outbox WHERE name = 'settled'`).Scan(&count); err != nil || count != 4 {
		t.Fatalf("already applied settlement reannounced: %d: %v", count, err)
	}
	assertLedger(t, s.env, 2, amount.Mul(decimal.NewFromInt(2)))
}

func TestSagaRoundsLegacyBookingAndConsultationRates(t *testing.T) {
	s := setupE2EOrders(t)
	ctx := t.Context()
	doctor := uuid.MustParse("21000000-0000-0000-0000-000000000002")
	start := tomorrowJakartaHour(12)
	for _, fixture := range []struct {
		sql  string
		args []any
	}{
		{`UPDATE booking_providers SET hourly_rate = 200000.25 WHERE id = $1`, []any{sagaProvider}},
		{`UPDATE consultation_providers SET hourly_rate = 200000.75 WHERE id = $1`, []any{doctor}},
		{`INSERT INTO doctor_schedules (doctor_id, day_of_week, start_time, end_time, max_quota, is_active) VALUES ($1, $2, '00:00', '23:59', 5, true)`, []any{doctor, int(start.Add(7 * time.Hour).Weekday())}},
	} {
		if _, err := s.env.PGPool.Exec(ctx, fixture.sql, fixture.args...); err != nil {
			t.Fatal(err)
		}
	}
	sagatest.StartRelay(t, s.env)
	patient := s.loginSeededPatient(t)
	if rec := s.doRequest(http.MethodPost, "/api/v1/bookings", booking.CreateBookingRequest{HealthcareProviderID: sagaProvider, StartTime: start, EndTime: start.Add(2 * time.Hour), ServiceAddress: "Jakarta"}, patient); rec.Code != http.StatusCreated {
		t.Errorf("legacy booking rate: %d %s", rec.Code, rec.Body)
	}
	if rec := s.doRequest(http.MethodPost, "/api/v1/consultations", map[string]any{"doctor_id": doctor, "scheduled_start": start}, patient); rec.Code != http.StatusCreated {
		t.Errorf("legacy consultation rate: %d %s", rec.Code, rec.Body)
	}
	if t.Failed() {
		return
	}
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		var count int
		err := s.env.PGPool.QueryRow(ctx, `SELECT count(*) FROM payment_orders o JOIN payments p ON o.order_ref = COALESCE(p.booking_id, p.consultation_id) WHERE o.amount = p.gross_amount AND (o.order_type = 'BOOKING' AND o.amount = 400001 OR o.order_type = 'CONSULTATION' AND o.amount = 200001)`).Scan(&count)
		return count == 2, err
	})
}

func TestSagaSettlementRetryBackoff(t *testing.T) {
	s := setupE2EOrders(t)
	ctx := t.Context()
	start := tomorrowJakartaHour(10)
	amount := decimal.NewFromInt(200000)
	_, order := insertE2EBookingPayment(ctx, t, s.env, sagaPatient, sagaProvider, start, start.Add(time.Hour), amount, "PENDING_PAYMENT")
	if _, err := s.env.PGPool.Exec(ctx, `UPDATE payments SET settlement_retry_count = 10 WHERE order_id = $1`, order); err != nil {
		t.Fatal(err)
	}
	deliverSettlement(t, s, order, amount)
	repo := payment.NewRepository(s.env.PGPool)
	for attempt, delay := range []int{2, 4, 8, 16, 32, 64, 128, 256, 512, 1024, 1440, 1440} {
		for i, age := range []int{delay - 1, delay + 1} {
			if _, err := s.env.PGPool.Exec(ctx, `UPDATE payments SET settlement_announced_at = now() - $2::int * interval '1 minute' WHERE order_id = $1`, order, age); err != nil {
				t.Fatal(err)
			}
			if err := repo.ReannounceSettlements(ctx); err != nil {
				t.Fatal(err)
			}
			var count int
			if err := s.env.PGPool.QueryRow(ctx, `SELECT count(*) FROM outbox WHERE aggregate_id = $1 AND name = 'settled'`, order).Scan(&count); err != nil || count != attempt+1+i {
				t.Fatalf("retry %d, delay %d min, age %d min: want %d events, got %d: %v", attempt+1, delay, age, attempt+1+i, count, err)
			}
		}
	}
}

func TestCancelledCheckoutHidesTokenAndRecordsLateSettlement(t *testing.T) {
	s := setupE2ESuite(t)
	patient := s.loginSeededPatient(t)
	start := tomorrowJakartaHour(10)
	rec := s.doRequest(http.MethodPost, "/api/v1/bookings", booking.CreateBookingRequest{
		HealthcareProviderID: sagaProvider, StartTime: start, EndTime: start.Add(time.Hour), ServiceAddress: "Jakarta",
	}, patient)
	var created struct{ Data booking.CreateBookingResponse }
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || rec.Code != http.StatusCreated || created.Data.PaymentDetails.SnapToken == "" {
		t.Fatalf("checkout: %d %s: %v", rec.Code, rec.Body.String(), err)
	}
	id, order := created.Data.BookingID, created.Data.PaymentDetails.OrderID
	check := func(status string) {
		t.Helper()
		for _, path := range []string{"/api/v1/payments/" + order, "/api/v1/payments"} {
			rec := s.doRequest(http.MethodGet, path, nil, patient)
			var envelope struct{ Data json.RawMessage }
			if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil || rec.Code != http.StatusOK {
				t.Fatalf("read %s: %d %s: %v", path, rec.Code, rec.Body.String(), err)
			}
			var items []payment.PaymentOwnerInfo
			if path == "/api/v1/payments" {
				if err := json.Unmarshal(envelope.Data, &items); err != nil {
					t.Fatal(err)
				}
			} else {
				items = make([]payment.PaymentOwnerInfo, 1)
				if err := json.Unmarshal(envelope.Data, &items[0]); err != nil {
					t.Fatal(err)
				}
			}
			if len(items) != 1 || items[0].OrderID != order || items[0].TransactionStatus != status {
				t.Fatalf("%s: expected %s for %s: %s", path, status, order, envelope.Data)
			}
			item := items[0]
			if status == "PENDING" {
				if item.PaymentToken == nil || item.RedirectURL == nil {
					t.Errorf("%s: pending checkout lost token or redirect", path)
				}
			} else if item.PaymentToken != nil || item.RedirectURL != nil ||
				!strings.Contains(string(envelope.Data), `"payment_token":null`) || !strings.Contains(string(envelope.Data), `"redirect_url":null`) {
				t.Errorf("%s: %s response must return null token and redirect", path, status)
			}
		}
	}
	check("PENDING")
	if rec := s.doRequest(http.MethodPatch, "/api/v1/bookings/"+id.String()+"/status", booking.UpdateBookingStatusRequest{Status: "CANCELLED"}, patient); rec.Code != http.StatusOK {
		t.Fatalf("cancel: %d %s", rec.Code, rec.Body.String())
	}
	sagatest.WaitStatus(t, s.env, "BOOKING", id, "CANCELLED")
	check("CANCEL")
	deliverSettlement(t, s, order, created.Data.TotalPrice)
	sagatest.WaitStatus(t, s.env, "BOOKING", id, "REQUIRES_REFUND")
	check("SETTLEMENT")
	assertLedger(t, s.env, 1, created.Data.TotalPrice)
}
