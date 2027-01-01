package ambulance_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/domain/ambulance"
	"github.com/bridge-care/backend/internal/domain/payment"
	"github.com/bridge-care/backend/internal/platform/authz"
	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/internal/testutil/sagatest"
)

type recoveringGateway struct{ calls atomic.Int32 }

func (g *recoveringGateway) CreateTransaction(_ context.Context, req *payment.CreateSnapTokenRequest) (*payment.CreateSnapTokenResponse, error) {
	if g.calls.Add(1) == 1 {
		return nil, errors.New("gateway unavailable")
	}
	return &payment.CreateSnapTokenResponse{OrderID: req.OrderID, Token: "amb-retry", RedirectURL: "https://example.test/snap"}, nil
}

func TestBillingRetryRecoversSingleAmbulancePayment(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	sagatest.StartRelay(t, env)
	ctx := t.Context()
	id := insertArrivalRequest(t, env, 0)
	testutil.CopyIdentityFixtures(t, env)
	gateway := &recoveringGateway{}
	cfg := &config.Config{}
	pay := payment.NewService(payment.NewRepository(env.PGPool), cfg, env.RedisClient, gateway)
	svc := ambulance.NewService(ambulance.NewRepository(env.PGPool), env.RedisClient, pay, nil, cfg)
	res, err := svc.UpdateStatus(ctx, authz.Subject{UserID: uuid.New(), Role: "DISPATCHER"}, id, "ARRIVED_HOSPITAL")
	if err != nil || res.CurrentStatus != "ARRIVED_HOSPITAL" || res.PaymentDetails != nil {
		t.Fatalf("expected arrival with pending bill, got %+v: %v", res, err)
	}
	if _, err := env.PGPool.Exec(ctx, `UPDATE payments SET expiry_time = now() - interval '1 hour' WHERE ambulance_request_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if err := payment.NewRepository(env.PGPool).ExpirePending(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := env.PGPool.Exec(ctx, `UPDATE ambulance_requests SET billing_next_attempt_at = now() WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() { svc.RunBilling(runCtx) })
	}
	defer func() {
		cancel()
		wg.Wait()
	}()
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		var issued bool
		err := env.PGPool.QueryRow(ctx, `SELECT billing_status = 'ISSUED' FROM ambulance_requests WHERE id = $1`, id).Scan(&issued)
		return issued, err
	})
	var owner uuid.UUID
	var count int
	if err := env.PGPool.QueryRow(ctx, `SELECT patient_id, (SELECT count(*) FROM payments WHERE ambulance_request_id = $1) FROM ambulance_requests WHERE id = $1`, id).Scan(&owner, &count); err != nil || count != 1 || gateway.calls.Load() != 2 {
		t.Fatalf("expected one payment after two gateway calls, count=%d calls=%d: %v", count, gateway.calls.Load(), err)
	}
	assertBillAudit(t, env, id, "ORDER-arrival-0")
	bill, err := pay.GetPaymentAuthorized(ctx, authz.Subject{Role: "PATIENT", UserID: owner}, "ORDER-arrival-0")
	if err != nil || bill.PaymentToken == nil || *bill.PaymentToken != "amb-retry" || time.Until(bill.ExpiryTime) < 24*time.Hour-time.Minute || time.Until(bill.ExpiryTime) > 24*time.Hour {
		t.Fatalf("expected patient to retrieve renewed token: %+v %v", bill, err)
	}
}

func assertBillAudit(t *testing.T, env *testutil.TestEnv, id uuid.UUID, orderID string) {
	t.Helper()
	var count int
	var same bool
	err := env.PGPool.QueryRow(t.Context(), `SELECT count(*), COALESCE(bool_and(e.xmin = a.xmin),FALSE) FROM outbox e CROSS JOIN ambulance_requests a
 WHERE a.id=$1 AND e.source='ambulance' AND e.name='audit_recorded' AND e.payload->>'action'='AMBULANCE_BILLED' AND e.payload->>'entity_id'=$2`, id, orderID).Scan(&count, &same)
	if err != nil || count != 1 || !same {
		t.Fatalf("billing audit not written once with ISSUED: count=%d same_tx=%v %v", count, same, err)
	}
}
