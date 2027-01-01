package payment

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"net"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/health"
	healthv1 "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	paymentcontract "github.com/bridge-care/backend/internal/contracts/payment"
	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/logger"
	paymentv1 "github.com/bridge-care/backend/proto/payment/v1"
)

type snapRPC struct {
	paymentv1.UnimplementedPaymentServiceServer
	tokens    config.PaymentTokens
	initiator paymentcontract.Initiator
}

func newGRPCServer(tokens config.PaymentTokens, initiator paymentcontract.Initiator) (*grpc.Server, *health.Server) {
	server := grpc.NewServer(grpc.MaxRecvMsgSize(paymentcontract.GRPCMessageLimit), grpc.MaxSendMsgSize(paymentcontract.GRPCMessageLimit), grpc.WaitForHandlers(true), grpc.StatsHandler(otelgrpc.NewServerHandler()))
	paymentv1.RegisterPaymentServiceServer(server, &snapRPC{tokens: tokens, initiator: initiator})
	checks := health.NewServer()
	checks.SetServingStatus(paymentv1.PaymentService_ServiceDesc.ServiceName, healthv1.HealthCheckResponse_SERVING)
	healthv1.RegisterHealthServer(server, checks)
	return server, checks
}

func startGRPC(cfg *config.Config, initiator paymentcontract.Initiator, stopped chan struct{}) (func(), error) {
	listener, err := net.Listen("tcp", cfg.PaymentGRPCAddr)
	if err != nil {
		return nil, err
	}
	return serveGRPC(listener, cfg.PaymentTokens, initiator, stopped), nil
}

func serveGRPC(listener net.Listener, tokens config.PaymentTokens, initiator paymentcontract.Initiator, stopped chan struct{}) func() {
	server, checks := newGRPCServer(tokens, initiator)
	go func() {
		defer close(stopped)
		if err := server.Serve(listener); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			logger.Error("payment gRPC listener failed")
		}
	}()
	return func() {
		checks.Shutdown()
		force := time.AfterFunc(10*time.Second, server.Stop)
		defer force.Stop()
		server.GracefulStop()
		<-stopped
	}
}

func grpcListenerCheck(stopped <-chan struct{}) func(context.Context) error {
	return func(context.Context) error {
		select {
		case <-stopped:
			return errors.New("payment gRPC listener is down")
		default:
			return nil
		}
	}
}

func (s *snapRPC) CreateSnapTransaction(ctx context.Context, msg *paymentv1.CreateSnapTransactionRequest) (*paymentv1.CreateSnapTransactionResponse, error) {
	req := &paymentcontract.CreateSnapTokenRequest{
		OrderID:     msg.GetOrderId(),
		GrossAmount: decimal.NewFromInt(msg.GetGrossAmount()),
	}
	var target, token string
	var dest **uuid.UUID
	switch in := msg.GetTarget().(type) {
	case *paymentv1.CreateSnapTransactionRequest_BookingId:
		target, dest, token = in.BookingId, &req.BookingID, s.tokens.Booking
	case *paymentv1.CreateSnapTransactionRequest_ConsultationId:
		target, dest, token = in.ConsultationId, &req.ConsultationID, s.tokens.Consultation
	case *paymentv1.CreateSnapTransactionRequest_AmbulanceRequestId:
		target, dest, token = in.AmbulanceRequestId, &req.AmbulanceRequestID, s.tokens.Ambulance
	default:
		return nil, status.Error(codes.InvalidArgument, "one payment target is required")
	}
	if !authorizedPaymentCaller(ctx, token) {
		return nil, status.Error(codes.Unauthenticated, "invalid payment caller credentials")
	}
	if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > paymentcontract.SnapTimeout+time.Second || ctx.Err() != nil {
		return nil, status.Error(codes.InvalidArgument, "payment deadline is missing or out of range")
	}
	id, targetErr := uuid.Parse(target)
	patient, patientErr := uuid.Parse(msg.GetPatientId())
	if targetErr != nil || patientErr != nil || id == uuid.Nil || patient == uuid.Nil || strings.TrimSpace(req.OrderID) == "" || len(req.OrderID) > 50 || msg.GetGrossAmount() < 1 || msg.GetGrossAmount() > 9999999999 {
		return nil, paymentStatus(paymentcontract.ErrValidation)
	}
	*dest, req.PatientID = &id, patient
	req.Customer.FullName, req.Customer.Email, req.Customer.Phone = msg.GetCustomerName(), msg.GetCustomerEmail(), msg.GetCustomerPhone()
	res, err := s.initiator.CreateSnapTransaction(ctx, req)
	if err != nil {
		return nil, paymentStatus(err)
	}
	return &paymentv1.CreateSnapTransactionResponse{OrderId: res.OrderID, Token: res.Token, RedirectUrl: res.RedirectURL}, nil
}

func authorizedPaymentCaller(ctx context.Context, expected string) bool {
	values := metadata.ValueFromIncomingContext(ctx, paymentcontract.GRPCTokenHeader)
	if expected == "" || len(values) != 1 {
		return false
	}
	token, ok := strings.CutPrefix(values[0], "Bearer ")
	if !ok || token == "" {
		return false
	}
	want, got := sha256.Sum256([]byte(expected)), sha256.Sum256([]byte(token))
	return subtle.ConstantTimeCompare(want[:], got[:]) == 1
}

func paymentStatus(err error) error {
	switch {
	case errors.Is(err, paymentcontract.ErrValidation):
		return status.Error(codes.InvalidArgument, "invalid Snap request")
	case errors.Is(err, paymentcontract.ErrOrderNotBillable):
		return status.Error(codes.FailedPrecondition, "order cannot be billed")
	default:
		return status.Error(codes.Unavailable, "payment service unavailable")
	}
}
