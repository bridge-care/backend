package booking_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/internal/testutil/sagatest"
	"github.com/bridge-care/backend/services/booking"
)

func TestBookingJobReconcilesExpiry(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	sagatest.StartRelay(t, env)
	ctx := t.Context()
	provider, patient := uuid.New(), uuid.New()
	start := time.Now().UTC().Add(24 * time.Hour).Truncate(time.Hour)
	var ids []uuid.UUID
	locks := make(map[string]string)
	for i := range 3 {
		id := uuid.New()
		ids = append(ids, id)
		slot := start.Add(time.Duration(i) * time.Hour)
		if _, err := env.PGPool.Exec(ctx, `
			INSERT INTO home_care_bookings (id, booking_code, patient_id, healthcare_provider_id, booking_period, service_address,
			 service_latitude, service_longitude, base_price, total_price, status, created_at)
			VALUES ($1, $2, $3, $4, tstzrange($5, $6, '[)'), 'Jakarta', -6.2, 106.8, 200000, 200000, 'PENDING_PAYMENT', NOW() - INTERVAL '25 minutes')`,
			id, "HC-EXP-"+id.String()[:8], patient, provider, slot, slot.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			continue
		}
		key := fmt.Sprintf("lock:slot:%s:%d", provider, slot.Unix())
		owner := id.String()
		if i == 2 {
			owner = uuid.NewString()
			locks[key] = owner
		} else {
			locks[key] = ""
		}
		if err := env.RedisClient.Set(ctx, key, owner, 15*time.Minute).Err(); err != nil {
			t.Fatal(err)
		}
	}
	runCtx, cancel := context.WithCancel(ctx)
	var jobs sync.WaitGroup
	t.Cleanup(func() { cancel(); jobs.Wait() })
	for range 2 {
		module := booking.New(env.PGPool, env.RedisClient, &config.Config{}, nil, nil)
		jobs.Go(func() { module.Jobs[0](runCtx) })
	}
	for _, id := range ids {
		sagatest.WaitStatus(t, env, "BOOKING", id, "EXPIRED")
	}
	for key, owner := range locks {
		testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
			get := env.RedisClient.Get(ctx, key)
			if owner == "" {
				exists, err := env.RedisClient.Exists(ctx, key).Result()
				return exists == 0, err
			}
			value, err := get.Result()
			return value == owner, err
		})
	}
	var snapshots int
	if err := env.PGPool.QueryRow(ctx, `SELECT count(*) FROM outbox WHERE source='booking' AND name='order_changed' AND payload->>'status'='EXPIRED'`).Scan(&snapshots); err != nil || snapshots != len(ids) {
		t.Fatalf("expected %d expiry snapshots, got %d: %v", len(ids), snapshots, err)
	}
}
