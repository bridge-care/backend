package payment

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	healthv1 "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	paymentcontract "github.com/bridge-care/backend/internal/contracts/payment"
	"github.com/bridge-care/backend/internal/platform/config"
	paymentv1 "github.com/bridge-care/backend/proto/payment/v1"
)

type grpcInitiator func(context.Context, *paymentcontract.CreateSnapTokenRequest) (*paymentcontract.CreateSnapTokenResponse, error)

func (initiate grpcInitiator) CreateSnapTransaction(ctx context.Context, req *paymentcontract.CreateSnapTokenRequest) (*paymentcontract.CreateSnapTokenResponse, error) {
	return initiate(ctx, req)
}

func grpcTestConn(t *testing.T, tokens config.PaymentTokens, initiator paymentcontract.Initiator) *grpc.ClientConn {
	t.Helper()
	listener := bufconn.Listen(16 << 10)
	server, _ := newGRPCServer(tokens, initiator)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient("passthrough:///payment", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
		return listener.DialContext(ctx)
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func grpcBookingRequest() *paymentv1.CreateSnapTransactionRequest {
	return &paymentv1.CreateSnapTransactionRequest{OrderId: "booking-order", PatientId: "60000000-0000-0000-0000-000000000006", GrossAmount: 125000, Target: &paymentv1.CreateSnapTransactionRequest_BookingId{BookingId: "60000000-0000-0000-0000-000000000009"}}
}

func TestGRPCPaymentAuthorizationAndDeadline(t *testing.T) {
	conn := grpcTestConn(t, config.PaymentTokens{Booking: "booking-token", Consultation: "consultation-token"}, grpcInitiator(func(_ context.Context, req *paymentcontract.CreateSnapTokenRequest) (*paymentcontract.CreateSnapTokenResponse, error) {
		return &paymentcontract.CreateSnapTokenResponse{OrderID: req.OrderID, Token: req.GrossAmount.String()}, nil
	}))
	client := paymentv1.NewPaymentServiceClient(conn)
	for _, tc := range []struct {
		name    string
		key     string
		timeout time.Duration
		code    codes.Code
	}{
		{"valid", "booking-token", time.Second, codes.OK},
		{"wrong", "wrong-token", time.Second, codes.Unauthenticated},
		{"other target", "consultation-token", time.Second, codes.Unauthenticated},
		{"empty", "", time.Second, codes.Unauthenticated},
		{"no deadline", "booking-token", 0, codes.InvalidArgument},
		{"distant deadline", "booking-token", time.Minute, codes.InvalidArgument},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := metadata.AppendToOutgoingContext(context.Background(), paymentcontract.GRPCTokenHeader, "Bearer "+tc.key)
			if tc.timeout != 0 {
				deadline, cancel := context.WithTimeout(ctx, tc.timeout)
				defer cancel()
				ctx = deadline
			}
			res, err := client.CreateSnapTransaction(ctx, grpcBookingRequest())
			if status.Code(err) != tc.code {
				t.Fatalf("gRPC status = %v; want %s", err, tc.code)
			}
			if tc.code == codes.OK && res.GetToken() != "125000" {
				t.Fatalf("wrong rupiah round-trip: %v", res)
			}
		})
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	res, err := healthv1.NewHealthClient(conn).Check(ctx, &healthv1.HealthCheckRequest{Service: paymentv1.PaymentService_ServiceDesc.ServiceName})
	if err != nil || res.GetStatus() != healthv1.HealthCheckResponse_SERVING {
		t.Fatalf("gRPC health = %v, %v", res, err)
	}
}

func TestGRPCPaymentErrorsDoNotExposeInternalMessage(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code codes.Code
	}{
		{paymentcontract.ErrValidation, codes.InvalidArgument},
		{paymentcontract.ErrOrderNotBillable, codes.FailedPrecondition},
		{paymentcontract.ErrSnapUnavailable, codes.Unavailable},
		{errors.New("internal gateway message"), codes.Unavailable},
	} {
		t.Run(tc.code.String(), func(t *testing.T) {
			conn := grpcTestConn(t, config.PaymentTokens{Booking: "booking-token"}, grpcInitiator(func(context.Context, *paymentcontract.CreateSnapTokenRequest) (*paymentcontract.CreateSnapTokenResponse, error) {
				return nil, tc.err
			}))
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			ctx = metadata.AppendToOutgoingContext(ctx, paymentcontract.GRPCTokenHeader, "Bearer booking-token")
			_, err := paymentv1.NewPaymentServiceClient(conn).CreateSnapTransaction(ctx, grpcBookingRequest())
			if status.Code(err) != tc.code || status.Convert(err).Message() == tc.err.Error() {
				t.Fatalf("unexpected public status: %v", err)
			}
		})
	}
}
