package ambulance

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	paymentcontract "github.com/bridge-care/backend/internal/contracts/payment"
	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/platform/events"
	"github.com/bridge-care/backend/internal/platform/ordersaga"
	"github.com/bridge-care/backend/internal/testutil"
)

type suspendedBill struct {
	started chan struct{}
	release chan struct{}
	err     error
}

func (b suspendedBill) CreateSnapTransaction(ctx context.Context, req *paymentcontract.CreateSnapTokenRequest) (*paymentcontract.CreateSnapTokenResponse, error) {
	close(b.started)
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-b.release:
		return &paymentcontract.CreateSnapTokenResponse{OrderID: req.OrderID, Token: "test-token"}, b.err
	}
}

func TestSettlementStopsAmbulanceBillingInFlight(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	if err := database.SeedAll(t.Context(), env.PGPool); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name       string
		replay     bool
		gatewayErr error
	}{
		{name: "first settlement then gateway failure", gatewayErr: errors.New("gateway already closed")},
		{name: "repeated settlement then gateway success", replay: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			id := uuid.New()
			code := "AMB-" + id.String()[:8]
			if _, err := env.PGPool.Exec(ctx, `INSERT INTO ambulance_requests (id, request_code, patient_id, pickup_address, pickup_latitude, pickup_longitude, status, total_fare, billing_status, billing_next_attempt_at)
				VALUES ($1, $2, '60000000-0000-0000-0000-000000000006', 'Jakarta', -6, 106, 'ARRIVED_HOSPITAL', 150000, 'PENDING', now())`, id, code); err != nil {
				t.Fatal(err)
			}
			gateway := suspendedBill{started: make(chan struct{}), release: make(chan struct{}), err: tc.gatewayErr}
			svc := NewService(NewRepository(env.PGPool), env.RedisClient, gateway, nil, &config.Config{})
			type result struct {
				pay *PostServicePayment
				err error
			}
			finished := make(chan result, 1)
			go func() {
				_, pay, err := svc.tryBilling(ctx, &id)
				finished <- result{pay, err}
			}()
			select {
			case <-gateway.started:
			case r := <-finished:
				t.Fatalf("billing ended before gateway call: %v", r.err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			at := time.Now().UTC().Truncate(time.Second)
			if tc.replay {
				if _, err := env.PGPool.Exec(ctx, `UPDATE ambulance_requests SET paid_at = $2, status = 'COMPLETED' WHERE id = $1`, id, at); err != nil {
					t.Fatal(err)
				}
			}
			settlement := ordersaga.Settlement{Target: ordersaga.Target{OrderID: "ORDER-" + code, Type: ordersaga.AmbulanceType, Ref: id}, At: at, Amount: decimal.NewFromInt(150000)}
			data, err := json.Marshal(settlement)
			if err != nil {
				t.Fatal(err)
			}
			if err := pgx.BeginFunc(ctx, env.PGPool, func(tx pgx.Tx) error {
				return PaymentSubscription().Handler(ctx, tx, events.Event{AggregateID: settlement.OrderID, Name: ordersaga.Settled, Data: data})
			}); err != nil {
				t.Fatal(err)
			}
			assertIssued := func() {
				var issued bool
				err := env.PGPool.QueryRow(ctx, `SELECT status = 'COMPLETED' AND paid_at = $2 AND billing_status = 'ISSUED' AND billing_next_attempt_at IS NULL FROM ambulance_requests WHERE id = $1`, id, at).Scan(&issued)
				if err != nil || !issued {
					t.Errorf("settlement did not close billing: %v", err)
				}
			}
			assertIssued()
			close(gateway.release)
			r := <-finished
			if r.err != nil || r.pay != nil {
				t.Errorf("paid request emitted an invoice or billing error: %+v %v", r.pay, r.err)
			}
			assertIssued()
			if err := pgx.BeginFunc(ctx, env.PGPool, func(tx pgx.Tx) error {
				return PaymentSubscription().Handler(ctx, tx, events.Event{AggregateID: settlement.OrderID, Name: ordersaga.Settled, Data: data})
			}); err != nil {
				t.Fatal(err)
			}
			var billed int
			if err := env.PGPool.QueryRow(ctx, `SELECT count(*) FROM outbox WHERE source='ambulance' AND name='audit_recorded' AND payload->>'action'='AMBULANCE_BILLED' AND payload->>'entity_id'=$1`, settlement.OrderID).Scan(&billed); err != nil || billed != 1 {
				t.Errorf("settlement replay should leave one billing audit, got %d: %v", billed, err)
			}
		})
	}
}

func TestSettlementDoesNotBackfillAuditForAlreadyIssuedLegacyBill(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	ctx := t.Context()
	if err := database.SeedAll(ctx, env.PGPool); err != nil {
		t.Fatal(err)
	}
	id := uuid.New()
	if _, err := env.PGPool.Exec(ctx, `INSERT INTO ambulance_requests (id,request_code,patient_id,pickup_address,pickup_latitude,pickup_longitude,status,total_fare,billing_status)
 VALUES ($1,'AMB-LEGACY','60000000-0000-0000-0000-000000000006','Jakarta',-6,106,'ARRIVED_HOSPITAL',150000,'ISSUED')`, id); err != nil {
		t.Fatal(err)
	}
	orderID := "ORDER-AMB-LEGACY"
	data, err := json.Marshal(ordersaga.Settlement{Target: ordersaga.Target{Ref: id, Type: ordersaga.AmbulanceType, OrderID: orderID}, At: time.Now().UTC(), Amount: decimal.NewFromInt(150000)})
	if err != nil {
		t.Fatal(err)
	}
	event := events.Event{AggregateID: orderID, Name: ordersaga.Settled, Data: data}
	for range 2 {
		if err := pgx.BeginFunc(ctx, env.PGPool, func(tx pgx.Tx) error { return PaymentSubscription().Handler(ctx, tx, event) }); err != nil {
			t.Fatal(err)
		}
	}
	var settled, audited bool
	if err := env.PGPool.QueryRow(ctx, `SELECT paid_at IS NOT NULL AND status='COMPLETED',EXISTS(SELECT 1 FROM outbox WHERE name='audit_recorded' AND payload->>'action'='AMBULANCE_BILLED' AND payload->>'entity_id'=$2) FROM ambulance_requests WHERE id=$1`, id, orderID).Scan(&settled, &audited); err != nil || !settled || audited {
		t.Fatalf("legacy bill settled=%v audit backfilled=%v: %v", settled, audited, err)
	}
}
