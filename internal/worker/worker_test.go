package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	goredis "github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/domain/consultation"
	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/platform/realtime"
	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/internal/testutil/sagatest"
)

func goredisZ(at time.Time, member string) goredis.Z {
	return goredis.Z{Score: float64(at.Unix()), Member: member}
}

func TestWorkerZSetWarningAndTerminationOnce(t *testing.T) {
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

	runner := NewRunner(env.PGPool, env.RedisClient, broker)
	consultation.ScheduleSessionTimers(ctx, env.RedisClient, cID, startedAt, 1800)

	runner.ProcessDueSchedules(ctx, startedAt.Add(1741*time.Second))
	runner.ProcessDueSchedules(ctx, startedAt.Add(1745*time.Second))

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

	runner.ProcessDueSchedules(ctx, startedAt.Add(1800*time.Second))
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

func TestWorkerReconciliationPaymentsAndWaitingRoomSLA(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	sagatest.StartRelay(t, env)
	ctx := context.Background()
	if err := database.SeedAll(ctx, env.PGPool); err != nil {
		t.Fatalf("seed db error: %v", err)
	}

	patientID := uuid.MustParse("60000000-0000-0000-0000-000000000006")
	nurseProviderID := uuid.MustParse("31000000-0000-0000-0000-000000000003")
	doctorProviderID := uuid.MustParse("21000000-0000-0000-0000-000000000002")

	start := time.Now().UTC().Add(24 * time.Hour).Truncate(time.Hour)
	bID := uuid.New()
	_, err := env.PGPool.Exec(ctx, `
		INSERT INTO home_care_bookings (id, booking_code, patient_id, healthcare_provider_id, booking_period, service_address, service_latitude, service_longitude, base_price, total_price, status, created_at)
		VALUES ($1, $2, $3, $4, tstzrange($5, $6, '[)'), 'Jakarta', -6.2, 106.8, 200000, 200000, 'PENDING_PAYMENT', NOW() - INTERVAL '25 minutes')
	`, bID, "HC-EXP-"+bID.String()[:8], patientID, nurseProviderID, start, start.Add(time.Hour))
	if err != nil {
		t.Fatalf("insert booking error: %v", err)
	}
	_, err = env.PGPool.Exec(ctx, `
		INSERT INTO payments (id, order_id, booking_id, gross_amount, currency, transaction_status, expiry_time)
		VALUES ($1, $2, $3, 200000, 'IDR', 'PENDING', NOW() - INTERVAL '1 minute')
	`, uuid.New(), "ORDER-HC-EXP-"+bID.String()[:8], bID)
	if err != nil {
		t.Fatalf("insert expired payment error: %v", err)
	}
	lockKey := fmt.Sprintf("lock:slot:%s:%d", nurseProviderID.String(), start.Unix())
	if err := env.RedisClient.Set(ctx, lockKey, bID.String(), 15*time.Minute).Err(); err != nil {
		t.Fatalf("set slot lock error: %v", err)
	}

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

	orphanStart := start.Add(3 * time.Hour)
	orphanBID := uuid.New()
	_, _ = env.PGPool.Exec(ctx, `
		INSERT INTO home_care_bookings (id, booking_code, patient_id, healthcare_provider_id, booking_period, service_address, service_latitude, service_longitude, base_price, total_price, status, created_at)
		VALUES ($1, $2, $3, $4, tstzrange($5, $6, '[)'), 'Jakarta', -6.2, 106.8, 200000, 200000, 'PENDING_PAYMENT', NOW() - INTERVAL '25 minutes')
	`, orphanBID, "HC-ORP-"+orphanBID.String()[:8], patientID, nurseProviderID, orphanStart, orphanStart.Add(time.Hour))

	runner := NewRunner(env.PGPool, env.RedisClient, realtime.NewBroker(env.RedisClient))
	runner.RunReconciliation(ctx)

	sagatest.WaitStatus(t, env, "BOOKING", bID, "EXPIRED")
	sagatest.WaitStatus(t, env, "BOOKING", orphanBID, "EXPIRED")
	sagatest.WaitStatus(t, env, "CONSULTATION", expConsID, "EXPIRED")
	sagatest.WaitStatus(t, env, "CONSULTATION", instantWaitID, "REQUIRES_REFUND")

	var expConsStatus, orphanBStatus string
	_ = env.PGPool.QueryRow(ctx, "SELECT status::text FROM consultations WHERE id = $1", expConsID).Scan(&expConsStatus)
	_ = env.PGPool.QueryRow(ctx, "SELECT status::text FROM home_care_bookings WHERE id = $1", orphanBID).Scan(&orphanBStatus)
	if expConsStatus != "EXPIRED" || orphanBStatus != "EXPIRED" {
		t.Fatalf("expected expired consultation & orphan booking EXPIRED, got cons=%s bkg=%s", expConsStatus, orphanBStatus)
	}

	var bookingStatus, instantStatus, futureStatus string
	_ = env.PGPool.QueryRow(ctx, "SELECT status::text FROM home_care_bookings WHERE id = $1", bID).Scan(&bookingStatus)
	_ = env.PGPool.QueryRow(ctx, "SELECT status::text FROM consultations WHERE id = $1", instantWaitID).Scan(&instantStatus)
	_ = env.PGPool.QueryRow(ctx, "SELECT status::text FROM consultations WHERE id = $1", futureWaitID).Scan(&futureStatus)

	if bookingStatus != "EXPIRED" {
		t.Fatalf("expected expired booking EXPIRED, got %s", bookingStatus)
	}
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		exists, err := env.RedisClient.Exists(ctx, lockKey).Result()
		return exists == 0, err
	})
	if instantStatus != "REQUIRES_REFUND" {
		t.Fatalf("expected waiting room SLA timeout REQUIRES_REFUND, got %s", instantStatus)
	}
	if futureStatus != "PAID_WAITING_DOCTOR" {
		t.Fatalf("expected future scheduled consultation to remain PAID_WAITING_DOCTOR, got %s", futureStatus)
	}

	var reason string
	var ledgerCount int
	_ = env.PGPool.QueryRow(ctx, `
		SELECT COUNT(*)
		FROM financial_ledger_entries
		WHERE order_id = $1
	`, instantOrderID).Scan(&ledgerCount)
	if ledgerCount != 0 {
		t.Fatalf("expected no duplicate CREDIT ledger entry in ReconcileWaitingRoomSLA, got %d (%s)", ledgerCount, reason)
	}

	otherStart := start.Add(6 * time.Hour)
	otherBID := uuid.New()
	_, _ = env.PGPool.Exec(ctx, `
		INSERT INTO home_care_bookings (id, booking_code, patient_id, healthcare_provider_id, booking_period, service_address, service_latitude, service_longitude, base_price, total_price, status, created_at)
		VALUES ($1, $2, $3, $4, tstzrange($5, $6, '[)'), 'Jakarta', -6.2, 106.8, 200000, 200000, 'PENDING_PAYMENT', NOW() - INTERVAL '25 minutes')
	`, otherBID, "HC-OWN-"+otherBID.String()[:8], patientID, nurseProviderID, otherStart, otherStart.Add(time.Hour))
	_, _ = env.PGPool.Exec(ctx, `
		INSERT INTO payments (id, order_id, booking_id, gross_amount, currency, transaction_status, expiry_time)
		VALUES ($1, $2, $3, 200000, 'IDR', 'PENDING', NOW() - INTERVAL '1 minute')
	`, uuid.New(), "ORDER-HC-OWN-"+otherBID.String()[:8], otherBID)
	otherLockKey := fmt.Sprintf("lock:slot:%s:%d", nurseProviderID.String(), otherStart.Unix())
	differentOwner := uuid.NewString()
	_ = env.RedisClient.Set(ctx, otherLockKey, differentOwner, 15*time.Minute).Err()
	runner.ReconcileExpiredOrders(ctx)
	if val, _ := env.RedisClient.Get(ctx, otherLockKey).Result(); val != differentOwner {
		t.Fatalf("expected worker not to delete slot lock owned by another booking, got %q", val)
	}

	zScore, zErr := env.RedisClient.ZScore(ctx, consultation.TerminationScheduleZSetKey, activeID.String()).Result()
	if zErr != nil || zScore <= 0 {
		t.Fatalf("expected recovered active session in termination ZSET, score=%v err=%v", zScore, zErr)
	}

	ambReqID := uuid.New()
	_, _ = env.PGPool.Exec(ctx, `
		INSERT INTO ambulance_requests (id, request_code, patient_id, pickup_address, pickup_latitude, pickup_longitude, status, total_fare)
		VALUES ($1, $2, $3, 'Jakarta', -6.2, 106.8, 'ARRIVED_HOSPITAL', 180000)
	`, ambReqID, "AMB-ORPH-"+ambReqID.String()[:6], patientID)
	_, _ = env.PGPool.Exec(ctx, `
		INSERT INTO payments (id, order_id, ambulance_request_id, gross_amount, currency, transaction_status, expiry_time)
		VALUES ($1, $2, $3, 180000, 'IDR', 'PENDING', NOW() - INTERVAL '2 minutes')
	`, uuid.New(), "ORDER-AMB-ORPH-"+ambReqID.String()[:6], ambReqID)

	nilBrokerRunner := NewRunner(env.PGPool, env.RedisClient, nil)
	nilBrokerRunner.ReconcileExpiredOrders(ctx)
	_ = env.RedisClient.ZAdd(ctx, consultation.WarningScheduleZSetKey, goredisZ(time.Now().Add(-time.Second), "invalid-uuid")).Err()
	_ = env.RedisClient.ZAdd(ctx, consultation.TerminationScheduleZSetKey, goredisZ(time.Now().Add(-time.Second), uuid.NewString())).Err()
	nilBrokerRunner.ProcessDueSchedules(ctx, time.Now().UTC())

	runCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	nilBrokerRunner.Run(runCtx)
}
