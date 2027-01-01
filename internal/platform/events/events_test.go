package events

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/bridge-care/backend/internal/testutil"
)

const testConsumer = "booking_payment"

type samplePayload struct {
	OrderID string `json:"order_id"`
}

func setupEvents(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := testutil.SetupTestEnv(t).PGPool
	_, err := pool.Exec(t.Context(), `CREATE TABLE IF NOT EXISTS test_event_effects (event_id UUID NOT NULL)`)
	if err != nil {
		t.Fatalf("create effects table error: %v", err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), `DROP TABLE IF EXISTS test_event_effects`); err != nil {
			t.Errorf("drop effects table error: %v", err)
		}
	})
	return pool
}

func appendSample(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		return Append(ctx, tx, "payment", "settled", uuid.NewString(), samplePayload{OrderID: "BKG-1"})
	})
	if err != nil {
		t.Fatalf("append event error: %v", err)
	}
}

func recordEffect(ctx context.Context, tx pgx.Tx, event Event) error {
	_, err := tx.Exec(ctx, `INSERT INTO test_event_effects (event_id) VALUES ($1)`, event.ID)
	return err
}

func sampleSubscription(handler Handler) Subscription {
	return Subscription{Consumer: testConsumer, Source: "payment", Names: []string{"settled"}, Handler: handler}
}

func countRows(t *testing.T, pool *pgxpool.Pool, query string) int {
	t.Helper()
	var count int
	if err := pool.QueryRow(context.Background(), query).Scan(&count); err != nil {
		t.Fatalf("count rows error: %v", err)
	}
	return count
}

func eventually(t *testing.T, timeout time.Duration, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met before timeout")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func runInBackground(t *testing.T, run func(context.Context)) context.CancelFunc {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		run(ctx)
	}()
	stop := func() {
		cancel()
		<-done
	}
	t.Cleanup(stop)
	return stop
}

func effects(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	return countRows(t, pool, `SELECT COUNT(*) FROM test_event_effects`)
}

func published(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	return countRows(t, pool, `SELECT COUNT(*) FROM outbox WHERE published_at IS NOT NULL`)
}

func TestAppendFollowsTransaction(t *testing.T) {
	pool := setupEvents(t)
	rollback := errors.New("rollback")
	err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		if err := Append(t.Context(), tx, "payment", "settled", "1", samplePayload{}); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("expected rollback error, got %v", err)
	}
	if got := countRows(t, pool, `SELECT COUNT(*) FROM outbox`); got != 0 {
		t.Fatalf("expected empty outbox after rollback, got %d", got)
	}
}

func TestAppendSerializesOnlySameAggregate(t *testing.T) {
	pool := setupEvents(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	first, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Rollback(t.Context()) }()
	if err := Append(ctx, first, "payment", "settled", "1", samplePayload{OrderID: "first"}); err != nil {
		t.Fatal(err)
	}
	var firstPID int32
	if err := first.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&firstPID); err != nil {
		t.Fatal(err)
	}
	secondPID := make(chan int32, 1)
	result := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		result <- pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			var pid int32
			if err := tx.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
				return err
			}
			secondPID <- pid
			return Append(ctx, tx, "payment", "settled", "1", samplePayload{OrderID: "second"})
		})
	}()
	defer func() { cancel(); <-done }()

	var pid int32
	select {
	case pid = <-secondPID:
	case err := <-result:
		t.Fatalf("second transaction did not start: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	eventually(t, 5*time.Second, func() bool {
		select {
		case err := <-result:
			t.Fatalf("second transaction finished before first committed: %v", err)
		default:
		}
		var blocked bool
		if err := pool.QueryRow(ctx, `SELECT $1 = ANY(pg_blocking_pids($2))`, firstPID, pid).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		return blocked
	})
	appendSample(ctx, t, pool)
	if err := first.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	var ordered bool
	if err := pool.QueryRow(ctx, `SELECT a.seq < b.seq FROM outbox a CROSS JOIN outbox b
		WHERE a.payload->>'order_id' = 'first' AND b.payload->>'order_id' = 'second'`).Scan(&ordered); err != nil || !ordered {
		t.Fatalf("expected seq in commit order, ordered=%t err=%v", ordered, err)
	}
}

func TestAppendRejectsInvalidEvent(t *testing.T) {
	cases := map[string][3]string{
		"source":    {"payment.x", "settled", "1"},
		"name":      {"payment", "Settled", "1"},
		"aggregate": {"payment", "settled", ""},
	}
	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			if err := Append(t.Context(), nil, input[0], input[1], input[2], nil); !errors.Is(err, ErrInvalidEvent) {
				t.Fatalf("expected ErrInvalidEvent, got %v", err)
			}
		})
	}
}

func TestLocalBusDeliversOnceWhenRelayRepeats(t *testing.T) {
	pool := setupEvents(t)
	received := make(chan Event, 2)
	bus := NewLocalBus(NewProcessor(pool), sampleSubscription(func(ctx context.Context, tx pgx.Tx, event Event) error {
		received <- event
		return recordEffect(ctx, tx, event)
	}))
	appendSample(t.Context(), t, pool)
	stop := runInBackground(t, NewRelay(pool, bus).Run)
	eventually(t, 10*time.Second, func() bool { return published(t, pool) == 1 })
	stop()

	event := <-received
	var payload samplePayload
	if err := event.Decode(&payload); err != nil || payload.OrderID != "BKG-1" || event.Version == 0 {
		t.Fatalf("unexpected event: %+v payload=%+v err=%v", event, payload, err)
	}

	if _, err := pool.Exec(t.Context(), `UPDATE outbox SET published_at = NULL`); err != nil {
		t.Fatalf("simulate relay crash error: %v", err)
	}
	runInBackground(t, NewRelay(pool, bus).Run)
	eventually(t, 10*time.Second, func() bool { return published(t, pool) == 1 })
	if got := effects(t, pool); got != 1 {
		t.Fatalf("expected one effect, got %d", got)
	}
}

func TestLocalBusRetriesOnlyFailedSubscriber(t *testing.T) {
	pool := setupEvents(t)
	failure := errors.New("first delivery fails")
	calls := 0
	first := sampleSubscription(func(ctx context.Context, tx pgx.Tx, event Event) error {
		calls++
		if calls == 1 {
			return errors.Join(recordEffect(ctx, tx, event), failure)
		}
		return nil
	})
	var deadlines []time.Time
	second := sampleSubscription(func(ctx context.Context, tx pgx.Tx, event Event) error {
		for range 2 {
			AfterCommit(ctx, func(ctx context.Context) {
				deadline, _ := ctx.Deadline()
				deadlines = append(deadlines, deadline)
			})
		}
		return recordEffect(ctx, tx, event)
	})
	second.Consumer = "reporting_payment"
	bus := NewLocalBus(NewProcessor(pool), first, second)
	event := Event{ID: uuid.New(), Source: "payment", Name: "settled", Data: []byte(`{}`)}
	if err := bus.Publish(t.Context(), event, 1); !errors.Is(err, failure) {
		t.Fatalf("expected first delivery failure, got %v", err)
	}
	if got := effects(t, pool); got != 1 {
		t.Fatalf("expected one effect after first delivery, got %d", got)
	}
	if err := bus.Publish(t.Context(), event, 2); err != nil {
		t.Fatal(err)
	}
	if got := effects(t, pool); got != 1 || calls != 2 {
		t.Fatalf("expected one effect and two calls to the failed subscriber, got effects=%d calls=%d", got, calls)
	}
	if len(deadlines) != 2 || !deadlines[0].Equal(deadlines[1]) || deadlines[0].IsZero() || time.Until(deadlines[0]) > 10*time.Second {
		t.Fatalf("expected one shared 10s hook deadline, got %v", deadlines)
	}
}

func TestProcessRollsBackFailedHandler(t *testing.T) {
	pool := setupEvents(t)
	processor := NewProcessor(pool)
	event := Event{ID: uuid.New(), Source: "payment", Name: "settled", AggregateID: "1", Data: []byte(`{}`)}
	hooks := 0

	failures := map[string]Handler{
		"error": func(ctx context.Context, tx pgx.Tx, event Event) error {
			AfterCommit(ctx, func(context.Context) { hooks++ })
			return errors.Join(recordEffect(ctx, tx, event), errors.New("handler failed"))
		},
		"panic": func(context.Context, pgx.Tx, Event) error { panic("handler panic") },
	}
	for name, handler := range failures {
		if err := processor.Process(t.Context(), sampleSubscription(handler), event, 1); err == nil {
			t.Fatalf("%s: expected handler failure", name)
		}
	}
	if got := effects(t, pool); got != 0 || hooks != 0 {
		t.Fatalf("expected no effect or hook, got effects=%d hooks=%d", got, hooks)
	}

	success := sampleSubscription(func(ctx context.Context, tx pgx.Tx, event Event) error {
		AfterCommit(ctx, func(context.Context) { hooks++ })
		return recordEffect(ctx, tx, event)
	})
	for range 2 {
		if err := processor.Process(t.Context(), success, event, 2); err != nil {
			t.Fatalf("process event error: %v", err)
		}
	}
	if got := effects(t, pool); got != 1 || hooks != 1 {
		t.Fatalf("expected one effect and hook, got effects=%d hooks=%d", got, hooks)
	}
}

func TestProcessMovesExhaustedEventToDeadEvents(t *testing.T) {
	pool := setupEvents(t)
	processor := NewProcessor(pool)
	event := Event{ID: uuid.New(), Source: "payment", Name: "settled", AggregateID: "1", Data: []byte(`{}`)}
	sub := sampleSubscription(func(context.Context, pgx.Tx, Event) error { return errors.New("always fails") })

	if err := processor.Process(t.Context(), sub, event, MaxAttempts-1); err == nil {
		t.Fatal("expected retryable failure before last attempt")
	}
	if got := countRows(t, pool, `SELECT COUNT(*) FROM dead_events`); got != 0 {
		t.Fatalf("expected no dead event yet, got %d", got)
	}
	if err := processor.Process(t.Context(), sub, event, MaxAttempts); err != nil {
		t.Fatalf("expected last attempt to settle, got %v", err)
	}
	if got := countRows(t, pool, `SELECT COUNT(*) FROM dead_events WHERE attempts = 10 AND last_error = 'always fails'`); got != 1 {
		t.Fatalf("expected one dead event, got %d", got)
	}
	calls := 0
	sub.Handler = func(ctx context.Context, tx pgx.Tx, event Event) error {
		calls++
		return recordEffect(ctx, tx, event)
	}
	if err := processor.Process(t.Context(), sub, event, 1); err != nil {
		t.Fatal(err)
	}
	if got := effects(t, pool); got != 0 || calls != 0 {
		t.Fatalf("expected dead event to skip handler, got effects=%d calls=%d", got, calls)
	}
}

func TestCleanupKeepsOnlyEventsWithinRetention(t *testing.T) {
	pool := setupEvents(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `
		INSERT INTO outbox (id, source, name, aggregate_id, payload, occurred_at, published_at)
		SELECT gen_random_uuid(), source, name, '1', '{}', CURRENT_TIMESTAMP - age, CURRENT_TIMESTAMP - published_age
		FROM (VALUES
			('identity', 'expired_pending', INTERVAL '4 days', NULL),
			('identity', 'expired_published', INTERVAL '4 days', INTERVAL '1 day'),
			('identity', 'keep_pending', INTERVAL '2 days', NULL),
			('identity', 'keep_published', INTERVAL '2 days', INTERVAL '1 day'),
			('payment', 'keep_pending', INTERVAL '40 days', NULL),
			('payment', 'expired_published', INTERVAL '40 days', INTERVAL '31 days'),
			('payment', 'keep_published', INTERVAL '40 days', INTERVAL '29 days')
		) AS seed(source, name, age, published_age)
	`); err != nil {
		t.Fatal(err)
	}
	processor := NewProcessor(pool)
	sub := sampleSubscription(func(context.Context, pgx.Tx, Event) error { return errors.New("dead event") })
	for _, item := range []struct {
		source, name string
		age          time.Duration
	}{
		{"identity", "expired_identity", 6*24*time.Hour + time.Hour},
		{"identity", "keep_identity", 5 * 24 * time.Hour},
		{"payment", "expired_payment", 40 * 24 * time.Hour},
		{"payment", "keep_payment", 40 * 24 * time.Hour},
	} {
		event := Event{ID: uuid.New(), Source: item.source, Name: item.name, OccurredAt: time.Now().Add(-item.age), Data: []byte(`{}`)}
		if err := processor.Process(ctx, sub, event, MaxAttempts); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `
		UPDATE dead_events SET failed_at = CURRENT_TIMESTAMP - INTERVAL '31 days' WHERE name = 'expired_payment';
		INSERT INTO inbox (consumer, event_id, processed_at) VALUES
			('expired', gen_random_uuid(), CURRENT_TIMESTAMP - INTERVAL '61 days'),
			('keep', gen_random_uuid(), CURRENT_TIMESTAMP - INTERVAL '59 days'),
			('pending', (SELECT id FROM outbox WHERE source = 'payment' AND name = 'keep_pending'), CURRENT_TIMESTAMP - INTERVAL '61 days');
	`); err != nil {
		t.Fatal(err)
	}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if err := cleanup(ctx, conn); err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct {
		query string
		want  int
	}{
		{`SELECT COUNT(*) FROM outbox WHERE name LIKE 'expired%'`, 0},
		{`SELECT COUNT(*) FROM outbox WHERE name LIKE 'keep%'`, 4},
		{`SELECT COUNT(*) FROM dead_events WHERE name LIKE 'expired%'`, 0},
		{`SELECT COUNT(*) FROM dead_events WHERE name LIKE 'keep%'`, 2},
		{`SELECT COUNT(*) FROM inbox WHERE consumer = 'expired'`, 0},
		{`SELECT COUNT(*) FROM inbox WHERE consumer = 'keep'`, 1},
		{`SELECT COUNT(*) FROM inbox WHERE consumer = 'pending'`, 1},
	} {
		if got := countRows(t, pool, item.query); got != item.want {
			t.Errorf("%s: expected %d, got %d", item.query, item.want, got)
		}
	}
}

type countingPublisher struct {
	mu   sync.Mutex
	seen map[uuid.UUID]int
}

func (p *countingPublisher) Publish(_ context.Context, event Event, _ int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seen[event.ID]++
	return nil
}

func TestOnlyOneRelayPublishes(t *testing.T) {
	pool := setupEvents(t)
	const total = 250
	for range total {
		appendSample(t.Context(), t, pool)
	}
	publisher := &countingPublisher{seen: make(map[uuid.UUID]int)}
	for range 3 {
		runInBackground(t, NewRelay(pool, publisher).Run)
	}
	eventually(t, 20*time.Second, func() bool { return published(t, pool) == total })
	publisher.mu.Lock()
	defer publisher.mu.Unlock()
	for id, count := range publisher.seen {
		if count != 1 {
			t.Fatalf("event %s published %d times", id, count)
		}
	}
}

type disconnectingJetStream struct {
	jetstream.JetStream
	disconnect func()
}

func (js disconnectingJetStream) Publish(context.Context, string, []byte, ...jetstream.PublishOpt) (*jetstream.PubAck, error) {
	js.disconnect()
	return nil, nats.ErrConnectionClosed
}

func (js disconnectingJetStream) CreateOrUpdateStream(context.Context, jetstream.StreamConfig) (jetstream.Stream, error) {
	js.disconnect()
	return nil, nats.ErrConnectionClosed
}

func TestRelayDoesNotCountBrokerDisconnectDuringPublish(t *testing.T) {
	server := testutil.StartNATS(t)
	for _, name := range []string{"stream_setup", "publish"} {
		t.Run(name, func(t *testing.T) {
			pool := setupEvents(t)
			appendSample(t.Context(), t, pool)
			bus, err := NewNATSBus(server.URL, "events-disconnect-test")
			if err != nil {
				t.Fatal(err)
			}
			defer bus.Close()
			bus.js = disconnectingJetStream{disconnect: bus.Close}
			bus.streams["payment"] = name == "publish"
			conn, err := pool.Acquire(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Release()
			_, err = NewRelay(pool, bus).publishPending(t.Context(), conn)
			if got := countRows(t, pool, `SELECT MAX(attempts) FROM outbox`); got != 0 {
				t.Errorf("expected zero attempts during outage, got %d", got)
			}
			if !errors.Is(err, ErrBrokerUnavailable) {
				t.Errorf("expected broker unavailable, got %v", err)
			}
		})
	}
}

func TestNATSBusSurvivesBrokerOutageAndDuplicates(t *testing.T) {
	pool := setupEvents(t)
	server := testutil.StartNATS(t)
	bus, err := NewNATSBus(server.URL, "events-test")
	if err != nil {
		t.Fatalf("create nats bus error: %v", err)
	}
	t.Cleanup(bus.Close)

	var attempts atomic.Int32
	sub := sampleSubscription(func(ctx context.Context, tx pgx.Tx, event Event) error {
		if attempts.Add(1) == 1 {
			return errors.New("first delivery fails")
		}
		return recordEffect(ctx, tx, event)
	})
	processor := NewProcessor(pool)
	runInBackground(t, func(ctx context.Context) { bus.Consume(ctx, processor, sub) })
	runInBackground(t, NewRelay(pool, bus).Run)

	appendSample(t.Context(), t, pool)
	eventually(t, 30*time.Second, func() bool { return effects(t, pool) == 1 })

	server.Stop(t)
	eventually(t, 15*time.Second, func() bool { return !bus.Healthy() })
	appendSample(t.Context(), t, pool)
	time.Sleep(3 * time.Second)
	if got := countRows(t, pool, `SELECT COUNT(*) FROM outbox WHERE published_at IS NULL AND attempts = 0`); got != 1 {
		t.Fatalf("expected event to wait in outbox, got %d", got)
	}
	server.Start(t)
	eventually(t, 60*time.Second, func() bool { return effects(t, pool) == 2 })

	var event Event
	if err := pool.QueryRow(t.Context(), `SELECT id, source, name, payload FROM outbox ORDER BY seq LIMIT 1`).
		Scan(&event.ID, &event.Source, &event.Name, &event.Data); err != nil {
		t.Fatalf("load event error: %v", err)
	}
	before := attempts.Load()
	if _, err := bus.conn.Request(event.Subject(), mustEnvelope(t, event), 5*time.Second); err != nil {
		t.Fatalf("publish duplicate error: %v", err)
	}
	appendSample(t.Context(), t, pool)
	eventually(t, 30*time.Second, func() bool { return effects(t, pool) == 3 })
	if got := attempts.Load() - before; got != 1 {
		t.Fatalf("expected duplicate to skip handler, got %d handler calls", got)
	}
}

func TestNATSBusRecreatesDeletedConsumer(t *testing.T) {
	pool := setupEvents(t)
	server := testutil.StartNATS(t)
	bus, err := NewNATSBus(server.URL, "events-test")
	if err != nil {
		t.Fatalf("create nats bus error: %v", err)
	}
	t.Cleanup(bus.Close)
	processor := NewProcessor(pool)
	sub := sampleSubscription(recordEffect)
	runInBackground(t, func(ctx context.Context) { bus.Consume(ctx, processor, sub) })
	runInBackground(t, NewRelay(pool, bus).Run)
	appendSample(t.Context(), t, pool)
	eventually(t, 30*time.Second, func() bool { return effects(t, pool) == 1 })

	if err := bus.js.DeleteStream(t.Context(), streamName("payment")); err != nil {
		t.Fatalf("delete stream error: %v", err)
	}
	appendSample(t.Context(), t, pool)
	eventually(t, 60*time.Second, func() bool { return effects(t, pool) == 2 })
}

func TestTraceContextReachesHandler(t *testing.T) {
	previous := otel.GetTextMapPropagator()
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTextMapPropagator(previous) })
	pool := setupEvents(t)

	parent := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: trace.TraceID{1}, SpanID: trace.SpanID{1}, TraceFlags: trace.FlagsSampled,
	})
	appendSample(trace.ContextWithSpanContext(t.Context(), parent), t, pool)
	received := make(chan trace.TraceID, 1)
	bus := NewLocalBus(NewProcessor(pool), sampleSubscription(func(ctx context.Context, _ pgx.Tx, _ Event) error {
		received <- trace.SpanContextFromContext(ctx).TraceID()
		return nil
	}))
	runInBackground(t, NewRelay(pool, bus).Run)
	select {
	case got := <-received:
		if got != parent.TraceID() {
			t.Fatalf("expected trace %s, got %s", parent.TraceID(), got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("event not delivered")
	}
}

func TestRetryBackoff(t *testing.T) {
	cases := map[int]time.Duration{
		0: time.Second, 1: time.Second, 2: 2 * time.Second, 6: 32 * time.Second, 7: time.Minute, 50: time.Minute,
	}
	for attempt, want := range cases {
		if got := retryBackoff(attempt); got != want {
			t.Errorf("attempt %d: expected %s, got %s", attempt, want, got)
		}
	}
}

func TestNATSHealthTracksConsumerCreationAndRecovery(t *testing.T) {
	pool := setupEvents(t)
	natsServer := testutil.StartNATS(t)
	bus, err := NewNATSBus(natsServer.URL, "test-health-admin")
	if err != nil {
		t.Fatal(err)
	}
	defer bus.Close()
	ctx := t.Context()
	if err := bus.ensureStream(ctx, "payment"); err != nil {
		t.Fatal(err)
	}
	_, err = bus.js.CreateOrUpdateConsumer(ctx, streamName("payment"), jetstream.ConsumerConfig{
		Durable: testConsumer, DeliverSubject: "health.push", FilterSubject: subject("payment", "settled"),
	})
	if err != nil {
		t.Fatal(err)
	}
	sub := Subscription{Consumer: testConsumer, Source: "payment", Names: []string{"settled"}, Handler: func(context.Context, pgx.Tx, Event) error { return nil }}
	stop, check, err := StartWithHealth(ctx, pool, natsServer.URL, "health-test", sub)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if err := check(ctx); err == nil {
		t.Error("ready while pull consumer cannot be created")
	}
	if err := bus.js.DeleteConsumer(ctx, streamName("payment"), testConsumer); err != nil {
		t.Fatal(err)
	}
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) { return check(ctx) == nil, nil })
	if err := bus.js.DeleteConsumer(ctx, streamName("payment"), testConsumer); err != nil {
		t.Fatal(err)
	}
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) { return check(ctx) != nil, nil })
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) { return check(ctx) == nil, nil })
}
