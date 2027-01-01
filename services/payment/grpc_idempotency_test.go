package payment

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	paymentcontract "github.com/bridge-care/backend/internal/contracts/payment"
	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/paymentclient"
	"github.com/bridge-care/backend/internal/testutil"
)

type countedRPCGateway struct{ calls atomic.Int32 }

func (g *countedRPCGateway) CreateTransaction(_ context.Context, req *paymentcontract.CreateSnapTokenRequest) (*paymentcontract.CreateSnapTokenResponse, error) {
	g.calls.Add(1)
	return &paymentcontract.CreateSnapTokenResponse{OrderID: req.OrderID, Token: "issued-once", RedirectURL: "https://example.test/snap"}, nil
}

func TestGRPCSnapRetryAfterLostResponseKeepsOneCharge(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	gateway := &countedRPCGateway{}
	service := NewService(NewRepository(env.PGPool), &config.Config{AppEnv: "test"}, env.RedisClient, gateway)
	var rpcCalls atomic.Int32
	intercept := grpcInitiator(func(ctx context.Context, req *paymentcontract.CreateSnapTokenRequest) (*paymentcontract.CreateSnapTokenResponse, error) {
		res, err := service.CreateSnapTransaction(ctx, req)
		if err == nil && rpcCalls.Add(1) == 1 {
			return nil, errors.New("response discarded after persistence")
		}
		return res, err
	})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tokens := config.PaymentTokens{Booking: "booking-token"}
	server, _ := newGRPCServer(tokens, intercept)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	client, err := paymentclient.New(listener.Addr().String(), tokens)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	id := uuid.New()
	req := &paymentcontract.CreateSnapTokenRequest{OrderID: id.String(), BookingID: &id, PatientID: uuid.New(), GrossAmount: decimal.NewFromInt(150000)}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := client.CreateSnapTransaction(ctx, req); !errors.Is(err, paymentcontract.ErrSnapUnavailable) || rpcCalls.Load() != 1 {
		t.Fatalf("first call must fail without retry: err=%v, calls=%d", err, rpcCalls.Load())
	}
	res, err := client.CreateSnapTransaction(ctx, req)
	if err != nil || res.Token != "issued-once" || gateway.calls.Load() != 1 {
		t.Fatalf("replay: res=%v, err=%v, gateway calls=%d", res, err, gateway.calls.Load())
	}
}
