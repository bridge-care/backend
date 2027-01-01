package sagatest

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/bridge-care/backend/internal/domain/ambulance"
	"github.com/bridge-care/backend/internal/domain/booking"
	"github.com/bridge-care/backend/internal/domain/consultation"
	"github.com/bridge-care/backend/internal/domain/notification"
	"github.com/bridge-care/backend/internal/domain/payment"
	"github.com/bridge-care/backend/internal/domain/reporting"
	"github.com/bridge-care/backend/internal/platform/events"
	"github.com/bridge-care/backend/internal/platform/identitycopy"
	"github.com/bridge-care/backend/internal/platform/ordersaga"
	"github.com/bridge-care/backend/internal/testutil"
)

func Start(ctx context.Context, env *testutil.TestEnv) (func(), error) {
	subs := append(identitycopy.Subscriptions(), payment.Subscriptions()...)
	subs = append(subs, booking.PaymentSubscription(env.RedisClient), consultation.PaymentSubscription(), ambulance.PaymentSubscription())
	subs = append(subs, reporting.Subscriptions()...)
	subs = append(subs, notification.Subscriptions()...)
	return events.Start(ctx, env.PGPool, "", subs...)
}

func StartRelay(t *testing.T, env *testutil.TestEnv) {
	t.Helper()
	stop, err := Start(t.Context(), env)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
}

func PublishFixture(t *testing.T, env *testutil.TestEnv, store ordersaga.Store, id uuid.UUID) {
	t.Helper()
	ctx := t.Context()
	if err := pgx.BeginFunc(ctx, env.PGPool, func(tx pgx.Tx) error { return store.Append(ctx, tx, id) }); err != nil {
		t.Fatal(err)
	}
}

func WaitStatus(t *testing.T, env *testutil.TestEnv, kind string, id uuid.UUID, status string) {
	t.Helper()
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		var ready bool
		err := env.PGPool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM payment_orders WHERE order_type = $1 AND order_ref = $2 AND status = $3)`, kind, id, status).Scan(&ready)
		return ready, err
	})
}
