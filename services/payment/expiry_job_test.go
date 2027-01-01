package payment_test

import (
	"context"
	"testing"

	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/services/payment"
)

func TestPaymentModuleJobExpiresNewOrderPayment(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	id, order := seedPendingBookingPayment(ctx, t, env, 10, decimal.NewFromInt(200000), "PENDING_PAYMENT")
	if _, err := env.PGPool.Exec(ctx, `UPDATE payments SET expiry_time=now()-interval '1 second' WHERE order_id=$1`, order); err != nil {
		t.Fatal(err)
	}
	module := payment.New(env.PGPool, env.RedisClient, &config.Config{}, nil)
	jobs := module.Jobs
	if len(jobs) == 0 {
		t.Fatal("payment module has no reconciliation job")
	}
	done := make(chan struct{})
	go func() { defer close(done); jobs[0](ctx) }()
	defer func() { cancel(); <-done }()
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		var expired bool
		err := env.PGPool.QueryRow(ctx, `SELECT transaction_status='EXPIRE' AND
    EXISTS (SELECT 1 FROM outbox WHERE source='payment' AND name='closed' AND aggregate_id=$1
      AND payload->>'reason'='EXPIRED' AND payload->>'order_ref'=$2)
    FROM payments WHERE order_id=$1`, order, id.String()).Scan(&expired)
		return expired, err
	})
}
