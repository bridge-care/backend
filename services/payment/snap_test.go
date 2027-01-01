package payment_test

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"

	paymentcontract "github.com/bridge-care/backend/internal/contracts/payment"
	"github.com/bridge-care/backend/internal/domain/booking"
	"github.com/bridge-care/backend/internal/platform/authz"
	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/internal/testutil/sagatest"
	"github.com/bridge-care/backend/services/payment"
)

type countingSnap struct {
	calls   atomic.Int32
	started chan struct{}
	release chan struct{}
}

func (g *countingSnap) CreateTransaction(ctx context.Context, req *paymentcontract.CreateSnapTokenRequest) (*paymentcontract.CreateSnapTokenResponse, error) {
	n := g.calls.Add(1)
	if n == 1 {
		close(g.started)
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-g.release:
		return &paymentcontract.CreateSnapTokenResponse{OrderID: req.OrderID, Token: fmt.Sprint(n), RedirectURL: "https://example.test/snap"}, nil
	}
}

func TestConcurrentSnapUsesCommittedPaymentAndReusesToken(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	sagatest.StartRelay(t, env)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	amount := decimal.NewFromInt(200000)
	bookingID, orderID := seedPendingBookingPayment(ctx, t, env, 12, amount, "PENDING_PAYMENT")
	if _, err := env.PGPool.Exec(ctx, `DELETE FROM payments WHERE order_id = $1`, orderID); err != nil {
		t.Fatal(err)
	}
	gateway := &countingSnap{started: make(chan struct{}), release: make(chan struct{})}
	released := false
	defer func() {
		if !released {
			close(gateway.release)
		}
	}()
	svc := payment.NewService(payment.NewRepository(env.PGPool), &config.Config{}, env.RedisClient, gateway)
	req := paymentcontract.CreateSnapTokenRequest{
		OrderID: orderID, BookingID: &bookingID, GrossAmount: amount, PatientID: uuid.MustParse("60000000-0000-0000-0000-000000000006"),
	}
	type result struct {
		resp *paymentcontract.CreateSnapTokenResponse
		err  error
	}
	results := make(chan result, 2)
	call := func() {
		res, err := svc.CreateSnapTransaction(ctx, &req)
		results <- result{res, err}
	}
	go call()
	select {
	case <-gateway.started:
	case fail := <-results:
		t.Fatalf("gateway did not start: %v", fail.err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var pending bool
	if err := env.PGPool.QueryRow(ctx, `SELECT transaction_status = 'PENDING' AND payment_token IS NULL FROM payments WHERE order_id = $1`, orderID).Scan(&pending); err != nil || !pending {
		t.Fatalf("expected pending reservation before gateway call: %v", err)
	}
	tracer := &snapWaitTracer{waiting: make(chan struct{}, 1)}
	poolConfig := env.PGPool.Config()
	poolConfig.ConnConfig.Tracer = tracer
	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); pool.Close() }()
	second := payment.NewService(payment.NewRepository(pool), &config.Config{}, env.RedisClient, gateway)
	go func() {
		res, err := second.CreateSnapTransaction(ctx, &req)
		results <- result{res, err}
	}()
	select {
	case <-tracer.waiting:
	case got := <-results:
		t.Fatalf("second caller did not wait: %+v", got)
	case <-time.After(5 * time.Second):
		t.Fatal("second caller never observed the active claim")
	}
	close(gateway.release)
	released = true
	for range 2 {
		got := <-results
		if got.err != nil || got.resp.Token != "1" {
			t.Fatalf("expected shared token, got %+v: %v", got.resp, got.err)
		}
	}
	if got, err := svc.CreateSnapTransaction(ctx, &req); err != nil || got.Token != "1" || gateway.calls.Load() != 1 {
		t.Fatalf("expected cached token without gateway call, got %+v: %v", got, err)
	}
	req.GrossAmount = amount.Add(decimal.NewFromInt(1000))
	if _, err := svc.CreateSnapTransaction(ctx, &req); !errors.Is(err, payment.ErrValidation) {
		t.Fatalf("expected changed amount to be rejected, got %v", err)
	}
}

type snapWaitTracer struct{ waiting chan struct{} }
type snapClaimQuery struct{}

func (tr *snapWaitTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	return context.WithValue(ctx, snapClaimQuery{}, strings.Contains(data.SQL, "snap_claim_until <= clock_timestamp()"))
}

func (tr *snapWaitTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	if claim, _ := ctx.Value(snapClaimQuery{}).(bool); claim && data.Err == nil && data.CommandTag.RowsAffected() == 0 {
		select {
		case tr.waiting <- struct{}{}:
		default:
		}
	}
}

func TestSnapDiscardsGatewayTokenAfterPaymentClosed(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	sagatest.StartRelay(t, env)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	amount := decimal.NewFromInt(200000)
	id, order := seedPendingBookingPayment(ctx, t, env, 13, amount, "PENDING_PAYMENT")
	gateway := &countingSnap{started: make(chan struct{}), release: make(chan struct{})}
	svc := payment.NewService(payment.NewRepository(env.PGPool), &config.Config{}, env.RedisClient, gateway)
	result := make(chan error, 1)
	go func() {
		resp, err := svc.CreateSnapTransaction(ctx, &paymentcontract.CreateSnapTokenRequest{OrderID: order, BookingID: &id, GrossAmount: amount, PatientID: uuid.MustParse("60000000-0000-0000-0000-000000000006")})
		if resp != nil {
			err = fmt.Errorf("unexpected token %q", resp.Token)
		}
		result <- err
	}()
	select {
	case <-gateway.started:
	case err := <-result:
		t.Fatalf("gateway did not start: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	sagatest.StartRelay(t, env)
	sub := authz.Subject{Role: "PATIENT", UserID: uuid.MustParse("60000000-0000-0000-0000-000000000006")}
	bkg := booking.NewService(booking.NewRepository(env.PGPool), env.RedisClient, svc)
	if _, err := bkg.MutateBookingStatus(ctx, sub, id, "CANCELLED"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		var closed bool
		err := env.PGPool.QueryRow(ctx, `SELECT transaction_status = 'CANCEL' FROM payments WHERE order_id = $1`, order).Scan(&closed)
		return closed, err
	})
	close(gateway.release)
	if err := <-result; !errors.Is(err, paymentcontract.ErrSnapUnavailable) {
		t.Fatalf("expected closed payment error without token: %v", err)
	}
	var absent bool
	if err := env.PGPool.QueryRow(ctx, `SELECT payment_token IS NULL FROM payments WHERE order_id = $1`, order).Scan(&absent); err != nil || !absent {
		t.Fatalf("cancelled payment has token: %v", err)
	}
}

type stoppedSnap struct{}

func (stoppedSnap) CreateTransaction(context.Context, *paymentcontract.CreateSnapTokenRequest) (*paymentcontract.CreateSnapTokenResponse, error) {
	runtime.Goexit()
	return nil, nil
}

func TestSnapTakesOverExpiredReservation(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	sagatest.StartRelay(t, env)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	amount := decimal.NewFromInt(200000)
	id, order := seedPendingBookingPayment(ctx, t, env, 14, amount, "PENDING_PAYMENT")
	if _, err := env.PGPool.Exec(ctx, `DELETE FROM payments WHERE order_id = $1`, order); err != nil {
		t.Fatal(err)
	}
	req := &paymentcontract.CreateSnapTokenRequest{OrderID: order, BookingID: &id, GrossAmount: amount, PatientID: uuid.MustParse("60000000-0000-0000-0000-000000000006")}
	stopped := make(chan struct{})
	returned := make(chan error, 1)
	repo := payment.NewRepository(env.PGPool)
	first := payment.NewService(repo, &config.Config{}, env.RedisClient, stoppedSnap{})
	go func() {
		defer close(stopped)
		_, err := first.CreateSnapTransaction(ctx, req)
		returned <- err
	}()
	select {
	case <-stopped:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case err := <-returned:
		t.Fatalf("issuer returned instead of stopping in gateway: %v", err)
	default:
	}
	var claim uuid.UUID
	if err := env.PGPool.QueryRow(ctx, `SELECT snap_claim_id FROM payments WHERE order_id = $1 AND payment_token IS NULL AND snap_claim_until > clock_timestamp()`, order).Scan(&claim); err != nil || claim == uuid.Nil {
		t.Fatalf("issuer did not leave an active reservation: %v", err)
	}
	if _, err := env.PGPool.Exec(ctx, `UPDATE payments SET snap_claim_until = clock_timestamp() - interval '1 second' WHERE order_id = $1`, order); err != nil {
		t.Fatal(err)
	}
	gateway := &countingSnap{started: make(chan struct{}), release: make(chan struct{})}
	close(gateway.release)
	svc := payment.NewService(payment.NewRepository(env.PGPool), &config.Config{}, env.RedisClient, gateway)
	res, err := svc.CreateSnapTransaction(ctx, req)
	if err != nil || res.Token != "1" {
		t.Fatalf("expired claim not recovered: %+v: %v", res, err)
	}
	var saved bool
	if err := env.PGPool.QueryRow(ctx, `SELECT payment_token = '1' AND snap_claim_id IS NULL AND snap_claim_until IS NULL FROM payments WHERE order_id = $1`, order).Scan(&saved); err != nil || !saved {
		t.Fatalf("takeover was not persisted: %v", err)
	}
}
