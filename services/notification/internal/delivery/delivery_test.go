package notification

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/textproto"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/events"
	"github.com/bridge-care/backend/internal/platform/ordersaga"
	"github.com/bridge-care/backend/internal/testutil"
	transport "github.com/bridge-care/backend/services/notification/internal/transport"
)

type fakeSender struct {
	calls      atomic.Int32
	failures   int32
	failureErr error
	started    chan struct{}
	release    chan struct{}
	body       string
}

func (f *fakeSender) Configured(string) bool { return true }

func (f *fakeSender) SendEmail(ctx context.Context, _, _, body string) error {
	n := f.calls.Add(1)
	if f.started != nil && n == 1 {
		close(f.started)
		select {
		case <-f.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if n <= f.failures {
		if f.failureErr != nil {
			return f.failureErr
		}
		return errors.New("temporary SMTP error")
	}
	f.body = body
	return nil
}

func (f *fakeSender) SendDevice(context.Context, string, string, string, map[string]string) error {
	return transport.ErrSkipped
}

func emit(t *testing.T, env *testutil.TestEnv, source, name, id string, at time.Time, payload any) {
	t.Helper()
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	bus := events.NewLocalBus(events.NewProcessor(env.PGPool), Subscriptions()...)
	if err := bus.Publish(t.Context(), events.Event{ID: uuid.New(), Source: source, Name: name, AggregateID: id, Version: time.Now().UnixNano(), OccurredAt: at, Data: data}, 1); err != nil {
		t.Fatal(err)
	}
}

func fixture(t *testing.T, env *testutil.TestEnv, age time.Duration, contact bool) (uuid.UUID, uuid.UUID) {
	t.Helper()
	order, user := uuid.New(), uuid.New()
	at := time.Now().Add(-age)
	if contact {
		emit(t, env, "identity", "user_changed", user.String(), at, map[string]any{"id": user, "email": "patient@example.test", "is_active": true})
	}
	p := map[string]any{"order_ref": order, "order_type": "BOOKING", "patient_id": user, "order_code": "HC-<script>&\"", "status": "CONFIRMED", "doctor_name": "RAHASIA NAKES", "address": "RAHASIA ALAMAT", "diagnosis": "RAHASIA DIAGNOSIS"}
	for range 2 {
		emit(t, env, "booking", "order_changed", order.String(), at, p)
	}
	return order, user
}

func expectCounts(t *testing.T, env *testutil.TestEnv, id uuid.UUID, status, channel string, want, attempts int) {
	t.Helper()
	var count int
	if err := env.PGPool.QueryRow(t.Context(), `SELECT count(*) FROM notification_deliveries WHERE order_ref=$1 AND status=$2 AND channel=$3 AND attempts=$4`, id, status, channel, attempts).Scan(&count); err != nil || count != want {
		t.Fatalf("%s %s after %d attempts: got %d want %d: %v", channel, status, attempts, count, want, err)
	}
}

func TestNotificationIgnoresReannouncedSettlement(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	order := uuid.New()
	at := time.Now()
	payload := map[string]any{
		"order_id": order.String(), "order_type": ordersaga.BookingType, "order_ref": order,
		"gross_amount": "200000", "settled_at": at, "reannounced": true,
	}
	emit(t, env, "payment", ordersaga.Settled, order.String(), at, payload)
	var count int
	if err := env.PGPool.QueryRow(t.Context(), `SELECT count(*) FROM notification_deliveries WHERE order_ref=$1`, order).Scan(&count); err != nil || count != 0 {
		t.Fatalf("reannounced settlement: got %d deliveries, want 0: %v", count, err)
	}

	delete(payload, "reannounced")
	emit(t, env, "payment", ordersaga.Settled, order.String(), at, payload)
	expectCounts(t, env, order, "PENDING", "EMAIL", 1, 0)
	expectCounts(t, env, order, "PENDING", "FCM", 1, 0)
}

func TestNotificationDedupRetriesAndEscapes(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	order, _ := fixture(t, env, 0, true)
	fake := &fakeSender{failures: 2}
	w := NewWorker(env.PGPool, fake)
	for i := 1; i <= 3; i++ {
		for {
			worked, err := w.DeliverNext(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if !worked {
				break
			}
		}
		if i < 3 {
			expectCounts(t, env, order, "PENDING", "EMAIL", 1, i)
			if _, err := env.PGPool.Exec(t.Context(), `UPDATE notification_deliveries SET next_attempt_at=now() WHERE status='PENDING'`); err != nil {
				t.Fatal(err)
			}
		}
	}
	expectCounts(t, env, order, "SENT", "EMAIL", 1, 3)
	expectCounts(t, env, order, "SKIPPED", "FCM", 1, 1)
	if fake.calls.Load() != 3 || !strings.Contains(fake.body, "HC-&lt;script&gt;&amp;&#34;") || strings.Contains(fake.body, "RAHASIA") {
		t.Fatalf("unexpected email (%d calls): %s", fake.calls.Load(), fake.body)
	}
}

func TestNotificationExpiredClaimAndConcurrentSenders(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	order, _ := fixture(t, env, 0, true)
	if _, err := env.PGPool.Exec(t.Context(), `UPDATE notification_deliveries SET status='SKIPPED' WHERE channel='FCM'`); err != nil {
		t.Fatal(err)
	}
	fake := &fakeSender{started: make(chan struct{}), release: make(chan struct{})}
	first := NewWorker(env.PGPool, fake)
	if _, err := first.claim(t.Context()); err != nil {
		t.Fatal(err)
	}
	second := NewWorker(env.PGPool, fake)
	if worked, err := second.DeliverNext(t.Context()); err != nil || worked {
		t.Fatalf("live abandoned claim was stolen: %v %v", worked, err)
	}
	if _, err := env.PGPool.Exec(t.Context(), `UPDATE notification_deliveries SET claim_until=clock_timestamp()-interval '1 second' WHERE claim_id IS NOT NULL`); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := second.DeliverNext(t.Context()); done <- err }()
	select {
	case <-fake.started:
	case err := <-done:
		t.Fatalf("no gateway call: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("claim not recovered")
	}
	worked, err := first.DeliverNext(t.Context())
	close(fake.release)
	if err != nil || worked {
		t.Fatalf("concurrent worker sent claimed delivery: %v %v", worked, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	expectCounts(t, env, order, "SENT", "EMAIL", 1, 1)
	if fake.calls.Load() != 1 {
		t.Fatalf("sent %d times", fake.calls.Load())
	}
}

func TestNotificationSkipsOldInactiveAndUnconfiguredChannels(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	old, _ := fixture(t, env, 25*time.Hour, true)
	expectCounts(t, env, old, "SKIPPED", "EMAIL", 1, 0)
	pending, user := fixture(t, env, 0, false)
	disabled := transport.NewNotificationService(t.Context(), transport.Config{}, env.PGPool)
	w := NewWorker(env.PGPool, &fakeSender{})
	for range 2 {
		if worked, err := w.DeliverNext(t.Context()); err != nil || !worked {
			t.Fatalf("missing contact was not processed: %v %v", worked, err)
		}
	}
	expectCounts(t, env, pending, "PENDING", "EMAIL", 1, 1)
	emit(t, env, "identity", "user_changed", user.String(), time.Now(), map[string]any{"id": user, "email": "patient@example.test", "is_active": true})
	if _, err := env.PGPool.Exec(t.Context(), `UPDATE notification_deliveries SET next_attempt_at=now()+interval '1 hour' WHERE order_ref=$1`, pending); err != nil {
		t.Fatal(err)
	}
	inactive, other := fixture(t, env, 0, false)
	emit(t, env, "identity", "user_changed", other.String(), time.Now(), map[string]any{"id": other, "email": "inactive@example.test", "is_active": false})
	fake := &metricsInactiveSender{}
	w = NewWorker(env.PGPool, fake)
	for range 2 {
		if _, err := w.DeliverNext(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if fake.calls.Load() != 0 {
		t.Fatalf("configured sender called for disabled patient: %d", fake.calls.Load())
	}
	if _, err := env.PGPool.Exec(t.Context(), `UPDATE notification_deliveries SET next_attempt_at=now() WHERE order_ref=$1`, pending); err != nil {
		t.Fatal(err)
	}
	w = NewWorker(env.PGPool, disabled)
	for range 2 {
		if worked, err := w.DeliverNext(t.Context()); err != nil || !worked {
			t.Fatalf("delivery not processed: %v %v", worked, err)
		}
	}
	expectCounts(t, env, pending, "SKIPPED", "EMAIL", 1, 2)
	expectCounts(t, env, inactive, "SKIPPED", "EMAIL", 1, 1)
}

func TestNotificationSkipsStaleEventsAfterRefund(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	user := uuid.New()
	at := time.Now()
	emit(t, env, "identity", "user_changed", user.String(), at, map[string]any{"id": user, "email": "patient@example.test", "is_active": true})
	refunded := uuid.New()
	fake := &fakeSender{}
	w := NewWorker(env.PGPool, fake)
	for _, tc := range []struct {
		name, source, kind string
		ref                uuid.UUID
		first, second      string
		wantFirst          string
		wantSecond         string
	}{
		{"konfirmasi masih tertunda", "booking", ordersaga.BookingType, refunded, "CONFIRMED", ordersaga.Refunded, "SKIPPED", "SENT"},
		{"konfirmasi tiba setelah refund", "booking", ordersaga.BookingType, uuid.New(), ordersaga.Refunded, "CONFIRMED", "SENT", "SKIPPED"},
		{"pembayaran tiba setelah refund", "booking", ordersaga.BookingType, uuid.New(), ordersaga.Refunded, ordersaga.Settled, "SENT", "SKIPPED"},
		{"menunggu dokter setelah refund", "consultation", ordersaga.ConsultationType, uuid.New(), ordersaga.Refunded, "PAID_WAITING_DOCTOR", "SENT", "SKIPPED"},
		{"status layanan setelah refund", "ambulance", ordersaga.AmbulanceType, uuid.New(), ordersaga.Refunded, "ARRIVED_HOSPITAL", "SENT", "SENT"},
		{"referensi pesanan berbeda", "booking", ordersaga.BookingType, uuid.New(), "CONFIRMED", "", "SENT", ""},
		{"jenis pesanan berbeda", "consultation", ordersaga.ConsultationType, refunded, "PAID_WAITING_DOCTOR", "", "SENT", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			order := ordersaga.Order{Ref: tc.ref, Type: tc.kind, PatientID: user, Code: "ORDER", SnapshotOnly: true}
			emit(t, env, tc.source, ordersaga.OrderChanged, tc.ref.String(), at, order)
			calls := fake.calls.Load()
			for _, name := range []string{tc.first, tc.second} {
				switch name {
				case "":
				case ordersaga.Refunded, ordersaga.Settled:
					emit(t, env, "payment", name, tc.ref.String(), at, ordersaga.Target{OrderID: tc.ref.String(), Ref: tc.ref, Type: tc.kind})
				default:
					order.Status, order.SnapshotOnly = name, false
					emit(t, env, tc.source, ordersaga.OrderChanged, tc.ref.String(), at, order)
				}
			}
			for {
				worked, err := w.DeliverNext(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				if !worked {
					break
				}
			}
			var wantCalls int32
			for _, notification := range [][2]string{{tc.first, tc.wantFirst}, {tc.second, tc.wantSecond}} {
				name, want := notification[0], notification[1]
				if name == "" {
					continue
				}
				if want == "SENT" {
					wantCalls++
				}
				var status string
				err := env.PGPool.QueryRow(t.Context(), `SELECT status FROM notification_deliveries WHERE order_type=$1 AND order_ref=$2 AND event_name=$3 AND channel='EMAIL'`, tc.kind, tc.ref, name).Scan(&status)
				if err != nil || status != want {
					t.Errorf("%s: got %q, want %q: %v", name, status, want, err)
				}
			}
			if got := fake.calls.Load() - calls; got != wantCalls {
				t.Errorf("email calls: got %d, want %d", got, wantCalls)
			}
		})
	}
}

func TestNotificationStopsAfterEightFailures(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	order, _ := fixture(t, env, 0, true)
	var output bytes.Buffer
	original := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(original) })
	w := NewWorker(env.PGPool, &fakeSender{failures: 99, failureErr: &textproto.Error{Code: 550, Msg: "rejected private@example.test password=SECRET device=PRIVATE-TOKEN body=PRIVATE-BODY"}})
	for i := 0; i < 8; i++ {
		for {
			worked, err := w.DeliverNext(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if !worked {
				break
			}
		}
		if _, err := env.PGPool.Exec(t.Context(), `UPDATE notification_deliveries SET next_attempt_at=now() WHERE status='PENDING'`); err != nil {
			t.Fatal(err)
		}
	}
	expectCounts(t, env, order, "FAILED", "EMAIL", 1, 8)
	var id uuid.UUID
	var cause string
	if err := env.PGPool.QueryRow(t.Context(), `SELECT d.id,l.error_reason FROM notification_deliveries d JOIN notification_logs l ON l.channel=d.channel WHERE d.order_ref=$1 AND l.status='FAILED'`, order).Scan(&id, &cause); err != nil || cause != "smtp_status_550" {
		t.Errorf("expected sanitized failed reason, got %q: %v", cause, err)
	}
	for _, value := range []string{id.String(), `"channel":"EMAIL"`, `"attempt":8`, "smtp_status_550"} {
		if !strings.Contains(output.String(), value) {
			t.Errorf("failure log missing %q", value)
		}
	}
	for _, secret := range []string{"private@example.test", "SECRET", "PRIVATE-TOKEN", "PRIVATE-BODY"} {
		if strings.Contains(fmt.Sprint(output.String(), cause), secret) {
			t.Errorf("failure leaked %q", secret)
		}
	}
	if worked, err := w.DeliverNext(t.Context()); err != nil || worked {
		t.Fatalf("failed delivery remained claimable: %v %v", worked, err)
	}
}

type deviceSender struct {
	fakeSender
	mu             sync.Mutex
	sent           []string
	failuresB      int
	permanentFirst bool
}

func (s *deviceSender) SendDevice(_ context.Context, token, _, _ string, _ map[string]string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = append(s.sent, token)
	if s.permanentFirst && token == "A" {
		return errors.New("FCM rejected token PRIVATE-TOKEN")
	}
	if !s.permanentFirst && token == "B" && s.failuresB == 0 {
		s.failuresB++
		return errors.New("temporary push error")
	}
	return nil
}

type metricsInactiveSender struct{ fakeSender }

func (f *metricsInactiveSender) SendDevice(context.Context, string, string, string, map[string]string) error {
	f.calls.Add(1)
	return nil
}

func TestNotificationDoesNotRepeatSuccessfulDevice(t *testing.T) {
	t.Run("partial retry", func(t *testing.T) { testDeviceRetry(t, false) })
	t.Run("permanent first-device failure", func(t *testing.T) { testDeviceRetry(t, true) })
}

func testDeviceRetry(t *testing.T, permanent bool) {
	env := testutil.SetupTestEnv(t)
	order, user := fixture(t, env, 0, true)
	if _, err := env.PGPool.Exec(t.Context(), `INSERT INTO users (id,email,password_hash,full_name,phone_number,role) VALUES ($1,'device@example.test','no-login','Patient','081234567890','PATIENT')`, user); err != nil {
		t.Fatal(err)
	}
	if _, err := env.PGPool.Exec(t.Context(), `INSERT INTO device_tokens (id,user_id,fcm_token) VALUES ('00000000-0000-0000-0000-000000000001',$1,'A'),('00000000-0000-0000-0000-000000000002',$1,'B')`, user); err != nil {
		t.Fatal(err)
	}
	if _, err := env.PGPool.Exec(t.Context(), `UPDATE notification_deliveries SET status='SKIPPED' WHERE channel='EMAIL'`); err != nil {
		t.Fatal(err)
	}
	fake := &deviceSender{permanentFirst: permanent}
	w := NewWorker(env.PGPool, fake)
	if worked, err := w.DeliverNext(t.Context()); err != nil || !worked {
		t.Fatalf("first claim: %v %v", worked, err)
	}
	if _, err := env.PGPool.Exec(t.Context(), `UPDATE notification_deliveries SET next_attempt_at=now() WHERE status='PENDING'`); err != nil {
		t.Fatal(err)
	}
	if worked, err := w.DeliverNext(t.Context()); err != nil || !worked {
		t.Fatalf("retry claim: %v %v", worked, err)
	}
	want := "A,B,B"
	status := "SENT"
	if permanent {
		want = "A,A,B"
		status = "PENDING"
	}
	expectCounts(t, env, order, status, "FCM", 1, 2)
	slices.Sort(fake.sent)
	if got := strings.Join(fake.sent, ","); got != want {
		t.Fatalf("unexpected device sends: %s", got)
	}
}

type slowPushSender struct {
	fakeSender
	latency      time.Duration
	mu           sync.Mutex
	completed    map[string]int
	active, peak int
}

func (s *slowPushSender) SendDevice(ctx context.Context, token, _, _ string, _ map[string]string) error {
	s.mu.Lock()
	s.active++
	s.peak = max(s.peak, s.active)
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.active--; s.mu.Unlock() }()
	timer := time.NewTimer(s.latency)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		s.mu.Lock()
		s.completed[token]++
		s.mu.Unlock()
		return nil
	}
}

func TestNotificationPushContinuesWithoutChargingUntriedDevices(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	order, user := fixture(t, env, 0, true)
	ctx := t.Context()
	if _, err := env.PGPool.Exec(ctx, `INSERT INTO users (id,email,password_hash,full_name,phone_number,role) VALUES ($1,'slow@example.test','no-login','Patient','081234567890','PATIENT')`, user); err != nil {
		t.Fatal(err)
	}
	if _, err := env.PGPool.Exec(ctx, `INSERT INTO device_tokens (user_id,fcm_token) SELECT $1,'device-'||n FROM generate_series(1,12) n`, user); err != nil {
		t.Fatal(err)
	}
	if _, err := env.PGPool.Exec(ctx, `UPDATE notification_deliveries SET status='SKIPPED' WHERE channel='EMAIL'; UPDATE notification_deliveries SET attempts=7 WHERE channel='FCM'`); err != nil {
		t.Fatal(err)
	}
	sender := &slowPushSender{latency: 100 * time.Millisecond, completed: map[string]int{}}
	w := NewWorker(env.PGPool, sender)
	w.pushTimeout = 175 * time.Millisecond
	for i := 0; i < 4; i++ {
		send, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		worked, err := w.DeliverNext(send)
		cancel()
		if err != nil || !worked {
			t.Fatalf("claim %d: worked=%v err=%v", i+1, worked, err)
		}
		var status string
		var attempts, receipts int
		err = env.PGPool.QueryRow(ctx, `SELECT d.status,d.attempts,(SELECT count(*) FROM notification_push_receipts r WHERE r.delivery_id=d.id) FROM notification_deliveries d WHERE order_ref=$1 AND channel='FCM'`, order).Scan(&status, &attempts, &receipts)
		if err != nil {
			t.Fatal(err)
		}
		if status == "SENT" {
			break
		}
		if status != "PENDING" || attempts != 7 || receipts == 0 {
			t.Fatalf("claim %d consumed a retry before all devices were attempted: %s attempts=%d receipts=%d", i+1, status, attempts, receipts)
		}
		if _, err := env.PGPool.Exec(ctx, `UPDATE notification_deliveries SET next_attempt_at=now() WHERE status='PENDING'`); err != nil {
			t.Fatal(err)
		}
	}
	expectCounts(t, env, order, "SENT", "FCM", 1, 8)
	sender.mu.Lock()
	defer sender.mu.Unlock()
	if len(sender.completed) != 12 || sender.peak > 5 || sender.peak < 2 || sender.active != 0 {
		t.Fatalf("devices=%d max_parallel=%d active=%d", len(sender.completed), sender.peak, sender.active)
	}
	for token, count := range sender.completed {
		if count != 1 {
			t.Errorf("%s sent %d times", token, count)
		}
	}
}

func TestNotificationPushWithoutProgressEventuallyFails(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	order, user := fixture(t, env, 0, true)
	ctx := t.Context()
	if _, err := env.PGPool.Exec(ctx, `INSERT INTO users (id,email,password_hash,full_name,phone_number,role) VALUES ($1,'stuck@example.test','no-login','Patient','081234567890','PATIENT')`, user); err != nil {
		t.Fatal(err)
	}
	if _, err := env.PGPool.Exec(ctx, `INSERT INTO device_tokens (user_id,fcm_token) VALUES ($1,'device-1')`, user); err != nil {
		t.Fatal(err)
	}
	if _, err := env.PGPool.Exec(ctx, `UPDATE notification_deliveries SET status='SKIPPED' WHERE channel='EMAIL'; UPDATE notification_deliveries SET attempts=6 WHERE channel='FCM'`); err != nil {
		t.Fatal(err)
	}
	w := NewWorker(env.PGPool, &slowPushSender{completed: map[string]int{}})
	w.pushTimeout = time.Minute
	for i := 0; i < 2; i++ {
		if worked, err := w.DeliverNext(ctx); err != nil || !worked {
			t.Fatalf("claim %d: worked=%v err=%v", i+1, worked, err)
		}
		if worked, err := w.DeliverNext(ctx); err != nil || worked {
			t.Fatalf("retry was scheduled without delay: worked=%v err=%v", worked, err)
		}
		if _, err := env.PGPool.Exec(ctx, `UPDATE notification_deliveries SET next_attempt_at=now() WHERE status='PENDING'`); err != nil {
			t.Fatal(err)
		}
	}
	expectCounts(t, env, order, "FAILED", "FCM", 1, 8)
}
