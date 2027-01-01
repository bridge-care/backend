package payment_test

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
	"github.com/bridge-care/backend/internal/platform/events"
	"github.com/bridge-care/backend/internal/platform/ordersaga"
	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/services/payment"
)

func TestSnapRejectsTerminalOrdersAndWrongPatient(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	svc := payment.NewService(payment.NewRepository(env.PGPool), &config.Config{AppEnv: "development"}, env.RedisClient)
	for _, status := range []string{"CANCELLED", "EXPIRED", "REQUIRES_REFUND", "REFUNDED", "wrong patient", "missing patient"} {
		t.Run(status, func(t *testing.T) {
			ctx := t.Context()
			id, patient := uuid.New(), uuid.New()
			req := paymentcontract.CreateSnapTokenRequest{OrderID: id.String(), BookingID: &id, PatientID: patient, GrossAmount: decimal.NewFromInt(200000)}
			want := paymentcontract.ErrSnapUnavailable
			switch status {
			case "wrong patient":
				projectBooking(t, env, id, uuid.New(), "PENDING_PAYMENT")
				want = payment.ErrValidation
			case "missing patient":
				req.PatientID = uuid.Nil
				want = payment.ErrValidation
			default:
				projectBooking(t, env, id, patient, status)
			}
			if res, err := svc.CreateSnapTransaction(ctx, &req); res != nil || !errors.Is(err, want) {
				t.Fatalf("checkout accepted: %+v: %v", res, err)
			}
			var exists bool
			if err := env.PGPool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM payments WHERE order_id=$1)`, req.OrderID).Scan(&exists); err != nil || exists {
				t.Fatalf("payment exists=%v: %v", exists, err)
			}
		})
	}
}

func TestCancellationClosesReservedPaymentBeforeAndAfterToken(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	for _, issued := range []bool{false, true} {
		name := "gateway in flight"
		if issued {
			name = "token issued"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			id, patient := uuid.New(), uuid.New()
			req := paymentcontract.CreateSnapTokenRequest{OrderID: id.String(), BookingID: &id, PatientID: patient, GrossAmount: decimal.NewFromInt(200000)}
			gateway := &countingSnap{started: make(chan struct{}), release: make(chan struct{})}
			svc := payment.NewService(payment.NewRepository(env.PGPool), &config.Config{}, env.RedisClient, gateway)
			done := make(chan error, 1)
			go func() { _, err := svc.CreateSnapTransaction(ctx, &req); done <- err }()
			select {
			case <-gateway.started:
			case err := <-done:
				t.Fatalf("gateway did not start: %v", err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if issued {
				close(gateway.release)
				if err := <-done; err != nil {
					t.Fatal(err)
				}
			}
			projectBooking(t, env, id, patient, "CANCELLED")
			if !issued {
				close(gateway.release)
				if err := <-done; !errors.Is(err, paymentcontract.ErrSnapUnavailable) {
					t.Fatalf("gateway token was not rejected: %v", err)
				}
			}
			var status string
			if err := env.PGPool.QueryRow(ctx, `SELECT transaction_status FROM payments WHERE order_id=$1`, req.OrderID).Scan(&status); err != nil || status != "CANCEL" {
				t.Fatalf("payment status=%s: %v", status, err)
			}
		})
	}
}

func projectBooking(t *testing.T, env *testutil.TestEnv, id, patient uuid.UUID, status string) {
	t.Helper()
	data, err := json.Marshal(ordersaga.Order{Ref: id, Type: ordersaga.BookingType, PatientID: patient, Status: status, Amount: decimal.NewFromInt(200000)})
	if err != nil {
		t.Fatal(err)
	}
	for _, sub := range payment.Subscriptions() {
		if sub.Source != "booking" {
			continue
		}
		if err := pgx.BeginFunc(t.Context(), env.PGPool, func(tx pgx.Tx) error {
			return sub.Handler(t.Context(), tx, events.Event{AggregateID: id.String(), Version: 1, Data: data})
		}); err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Fatal("booking projection not registered")
}
