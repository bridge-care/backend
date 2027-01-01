package consultation

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	goredis "github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/platform/realtime"
	"github.com/bridge-care/backend/internal/testutil"
)

func goredisZ(at time.Time, member string) goredis.Z {
	return goredis.Z{Score: float64(at.Unix()), Member: member}
}

func TestSchedulerZSetWarningAndTerminationOnce(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	ctx := context.Background()
	if err := database.SeedAll(ctx, env.PGPool); err != nil {
		t.Fatalf("seed db error: %v", err)
	}

	patientID := uuid.MustParse("60000000-0000-0000-0000-000000000006")
	doctorProviderID := uuid.MustParse("21000000-0000-0000-0000-000000000002")
	cID := uuid.New()
	startedAt := time.Now().UTC().Add(-29 * time.Minute)
	_, err := env.PGPool.Exec(ctx, `
		INSERT INTO consultations (id, consultation_code, patient_id, doctor_id, actual_started_at, max_duration_seconds, price, status)
		VALUES ($1, $2, $3, $4, $5, 1800, $6, 'ACTIVE')
	`, cID, "TC-WK-"+cID.String()[:8], patientID, doctorProviderID, startedAt, decimal.NewFromInt(150000))
	if err != nil {
		t.Fatalf("insert consultation error: %v", err)
	}

	broker := realtime.NewBroker(env.RedisClient)
	pubsub := broker.Subscribe(ctx, "consultation:channel:"+cID.String())
	defer func() { _ = pubsub.Close() }()
	_, _ = pubsub.Receive(ctx)

	runner := newScheduler(env.PGPool, env.RedisClient, broker)
	other := newScheduler(env.PGPool, env.RedisClient, broker)
	process := func(now time.Time) {
		var both sync.WaitGroup
		both.Go(func() { runner.ProcessDueSchedules(ctx, now) })
		both.Go(func() { other.ProcessDueSchedules(ctx, now) })
		both.Wait()
	}
	ScheduleSessionTimers(ctx, env.RedisClient, cID, startedAt, 1800)

	process(startedAt.Add(1741 * time.Second))
	process(startedAt.Add(1745 * time.Second))

	ch := pubsub.Channel()
	var warnings, terminations int
	collectDeadline := time.After(400 * time.Millisecond)
collectLoop1:
	for {
		select {
		case msg := <-ch:
			var envl realtime.EventEnvelope
			if json.Unmarshal([]byte(msg.Payload), &envl) == nil && envl.Event == "SESSION_WARNING" {
				warnings++
			}
		case <-collectDeadline:
			break collectLoop1
		}
	}
	if warnings != 1 {
		t.Fatalf("expected exactly 1 SESSION_WARNING, got %d", warnings)
	}

	process(startedAt.Add(1800 * time.Second))
	collectDeadline2 := time.After(400 * time.Millisecond)
collectLoop2:
	for {
		select {
		case msg := <-ch:
			var envl realtime.EventEnvelope
			if json.Unmarshal([]byte(msg.Payload), &envl) == nil && envl.Event == "SESSION_TERMINATED" {
				terminations++
			}
		case <-collectDeadline2:
			break collectLoop2
		}
	}
	if terminations != 1 {
		t.Fatalf("expected exactly 1 SESSION_TERMINATED, got %d", terminations)
	}

	var status string
	_ = env.PGPool.QueryRow(ctx, "SELECT status::text FROM consultations WHERE id = $1", cID).Scan(&status)
	if status != "CONSULTATION_ENDED" {
		t.Fatalf("expected CONSULTATION_ENDED, got %s", status)
	}
}

func TestSchedulerReconciliationPaymentsAndWaitingRoomSLA(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	ctx := context.Background()
	if err := database.SeedAll(ctx, env.PGPool); err != nil {
		t.Fatalf("seed db error: %v", err)
	}

	patientID := uuid.MustParse("60000000-0000-0000-0000-000000000006")
	doctorProviderID := uuid.MustParse("21000000-0000-0000-0000-000000000002")

	var err error
	instantWaitID := uuid.New()
	instantOrderID := "ORDER-TC-INST-" + instantWaitID.String()[:8]
	_, err = env.PGPool.Exec(ctx, `
		INSERT INTO consultations (id, consultation_code, patient_id, doctor_id, max_duration_seconds, price, status, paid_at)
		VALUES ($1, $2, $3, $4, 1800, 150000, 'PAID_WAITING_DOCTOR', NOW() - INTERVAL '11 minutes')
	`, instantWaitID, "TC-INST-"+instantWaitID.String()[:8], patientID, doctorProviderID)
	if err != nil {
		t.Fatalf("insert instant wait consultation error: %v", err)
	}
	_, err = env.PGPool.Exec(ctx, `
		INSERT INTO payments (id, order_id, consultation_id, gross_amount, currency, transaction_status, settlement_time, expiry_time)
		VALUES ($1, $2, $3, 150000, 'IDR', 'SETTLEMENT', NOW() - INTERVAL '11 minutes', NOW() + INTERVAL '5 minutes')
	`, uuid.New(), instantOrderID, instantWaitID)
	if err != nil {
		t.Fatalf("insert instant payment error: %v", err)
	}

	futureWaitID := uuid.New()
	futureOrderID := "ORDER-TC-FUT-" + futureWaitID.String()[:8]
	_, err = env.PGPool.Exec(ctx, `
		INSERT INTO consultations (id, consultation_code, patient_id, doctor_id, scheduled_start, max_duration_seconds, price, status, paid_at)
		VALUES ($1, $2, $3, $4, NOW() + INTERVAL '2 hours', 1800, 150000, 'PAID_WAITING_DOCTOR', NOW() - INTERVAL '15 minutes')
	`, futureWaitID, "TC-FUT-"+futureWaitID.String()[:8], patientID, doctorProviderID)
	if err != nil {
		t.Fatalf("insert future consultation error: %v", err)
	}
	_, err = env.PGPool.Exec(ctx, `
		INSERT INTO payments (id, order_id, consultation_id, gross_amount, currency, transaction_status, settlement_time, expiry_time)
		VALUES ($1, $2, $3, 150000, 'IDR', 'SETTLEMENT', NOW() - INTERVAL '15 minutes', NOW() + INTERVAL '5 minutes')
	`, uuid.New(), futureOrderID, futureWaitID)
	if err != nil {
		t.Fatalf("insert future payment error: %v", err)
	}

	activeID := uuid.New()
	_, err = env.PGPool.Exec(ctx, `
		INSERT INTO consultations (id, consultation_code, patient_id, doctor_id, actual_started_at, max_duration_seconds, price, status)
		VALUES ($1, $2, $3, $4, NOW() - INTERVAL '5 minutes', 1800, 150000, 'ACTIVE')
	`, activeID, "TC-REC-"+activeID.String()[:8], patientID, doctorProviderID)
	if err != nil {
		t.Fatalf("insert active consultation error: %v", err)
	}

	expConsID := uuid.New()
	_, _ = env.PGPool.Exec(ctx, `
		INSERT INTO consultations (id, consultation_code, patient_id, doctor_id, max_duration_seconds, price, status, created_at)
		VALUES ($1, $2, $3, $4, 1800, 150000, 'PENDING_PAYMENT', NOW() - INTERVAL '25 minutes')
	`, expConsID, "TC-EXP-"+expConsID.String()[:8], patientID, doctorProviderID)
	_, _ = env.PGPool.Exec(ctx, `
		INSERT INTO payments (id, order_id, consultation_id, gross_amount, currency, transaction_status, expiry_time)
		VALUES ($1, $2, $3, 150000, 'IDR', 'PENDING', NOW() - INTERVAL '2 minutes')
	`, uuid.New(), "ORDER-TC-EXP-"+expConsID.String()[:8], expConsID)

	runner := newScheduler(env.PGPool, env.RedisClient, nil)
	runner.RunReconciliation(ctx)
	for id, want := range map[uuid.UUID]string{expConsID: "EXPIRED", instantWaitID: "REQUIRES_REFUND", futureWaitID: "PAID_WAITING_DOCTOR"} {
		var status string
		if err := env.PGPool.QueryRow(ctx, "SELECT status::text FROM consultations WHERE id = $1", id).Scan(&status); err != nil || status != want {
			t.Fatalf("expected %s, got %s: %v", want, status, err)
		}
	}

	zScore, zErr := env.RedisClient.ZScore(ctx, TerminationScheduleZSetKey, activeID.String()).Result()
	if zErr != nil || zScore <= 0 {
		t.Fatalf("expected recovered active session in termination ZSET, score=%v err=%v", zScore, zErr)
	}

	_ = env.RedisClient.ZAdd(ctx, WarningScheduleZSetKey, goredisZ(time.Now().Add(-time.Second), "invalid-uuid")).Err()
	_ = env.RedisClient.ZAdd(ctx, TerminationScheduleZSetKey, goredisZ(time.Now().Add(-time.Second), uuid.NewString())).Err()
	runCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	runner.Run(runCtx)
}
