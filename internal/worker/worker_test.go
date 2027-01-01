package worker

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/internal/testutil/sagatest"
)

func TestWorkerReconcilesBookingExpiry(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	sagatest.StartRelay(t, env)
	ctx := context.Background()
	if err := database.SeedAll(ctx, env.PGPool); err != nil {
		t.Fatalf("seed db error: %v", err)
	}

	patientID := uuid.MustParse("60000000-0000-0000-0000-000000000006")
	nurseProviderID := uuid.MustParse("31000000-0000-0000-0000-000000000003")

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

	orphanStart := start.Add(3 * time.Hour)
	orphanBID := uuid.New()
	_, _ = env.PGPool.Exec(ctx, `
		INSERT INTO home_care_bookings (id, booking_code, patient_id, healthcare_provider_id, booking_period, service_address, service_latitude, service_longitude, base_price, total_price, status, created_at)
		VALUES ($1, $2, $3, $4, tstzrange($5, $6, '[)'), 'Jakarta', -6.2, 106.8, 200000, 200000, 'PENDING_PAYMENT', NOW() - INTERVAL '25 minutes')
	`, orphanBID, "HC-ORP-"+orphanBID.String()[:8], patientID, nurseProviderID, orphanStart, orphanStart.Add(time.Hour))

	runner := NewRunner(env.PGPool, env.RedisClient)
	runner.RunReconciliation(ctx)
	sagatest.WaitStatus(t, env, "BOOKING", bID, "EXPIRED")
	sagatest.WaitStatus(t, env, "BOOKING", orphanBID, "EXPIRED")
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		exists, err := env.RedisClient.Exists(ctx, lockKey).Result()
		return exists == 0, err
	})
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

	runCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	runner.Run(runCtx)
}
