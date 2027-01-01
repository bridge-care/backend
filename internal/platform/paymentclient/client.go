package paymentclient

import (
	"context"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	paymentcontract "github.com/bridge-care/backend/internal/contracts/payment"
	"github.com/bridge-care/backend/internal/platform/config"
	paymentv1 "github.com/bridge-care/backend/proto/payment/v1"
)

type Client struct {
	conn   *grpc.ClientConn
	client paymentv1.PaymentServiceClient
	tokens config.PaymentTokens
}

var _ paymentcontract.Initiator = (*Client)(nil)

func New(addr string, tokens config.PaymentTokens) (*Client, error) {
	connect := backoff.DefaultConfig
	connect.BaseDelay, connect.MaxDelay = 250*time.Millisecond, time.Second
	conn, err := grpc.NewClient("passthrough:///"+addr,
		grpc.WithConnectParams(grpc.ConnectParams{Backoff: connect, MinConnectTimeout: 2 * time.Second}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDisableRetry(), grpc.WithDisableServiceConfig(), grpc.WithNoProxy(),
		grpc.WithStatsHandler(otelgrpc.NewClientHandler()),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(paymentcontract.GRPCMessageLimit), grpc.MaxCallSendMsgSize(paymentcontract.GRPCMessageLimit)))
	if err != nil {
		return nil, err
	}
	return &Client{conn: conn, client: paymentv1.NewPaymentServiceClient(conn), tokens: tokens}, nil
}

func (c *Client) Close() error {
	return c.conn.Close()
}

func (c *Client) CreateSnapTransaction(ctx context.Context, req *paymentcontract.CreateSnapTokenRequest) (*paymentcontract.CreateSnapTokenResponse, error) {
	msg, token, err := encodeRequest(req, c.tokens)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, paymentcontract.SnapTimeout)
	defer cancel()
	if !c.waitForConnection(ctx) {
		return nil, paymentcontract.ErrSnapUnavailable
	}
	ctx = metadata.NewOutgoingContext(ctx, metadata.Pairs(paymentcontract.GRPCTokenHeader, "Bearer "+token))
	res, err := c.client.CreateSnapTransaction(ctx, msg)
	if err != nil {
		return nil, clientError(err)
	}
	if res.GetOrderId() != req.OrderID || res.GetToken() == "" || res.GetRedirectUrl() == "" {
		return nil, paymentcontract.ErrSnapUnavailable
	}
	return &paymentcontract.CreateSnapTokenResponse{OrderID: res.GetOrderId(), Token: res.GetToken(), RedirectURL: res.GetRedirectUrl()}, nil
}

func (c *Client) waitForConnection(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	for ctx.Err() == nil {
		state := c.conn.GetState()
		switch state {
		case connectivity.Ready:
			return true
		case connectivity.Shutdown:
			return false
		case connectivity.Idle:
			c.conn.Connect()
		}
		if !c.conn.WaitForStateChange(ctx, state) {
			return false
		}
	}
	return false
}

func encodeRequest(req *paymentcontract.CreateSnapTokenRequest, tokens config.PaymentTokens) (*paymentv1.CreateSnapTransactionRequest, string, error) {
	if req == nil || !req.GrossAmount.IsPositive() || !req.GrossAmount.IsInteger() || !req.GrossAmount.BigInt().IsInt64() {
		return nil, "", paymentcontract.ErrValidation
	}
	msg := &paymentv1.CreateSnapTransactionRequest{
		OrderId: req.OrderID, PatientId: req.PatientID.String(), GrossAmount: req.GrossAmount.IntPart(),
		CustomerName: req.Customer.FullName, CustomerEmail: req.Customer.Email, CustomerPhone: req.Customer.Phone,
	}
	switch {
	case req.BookingID != nil && req.ConsultationID == nil && req.AmbulanceRequestID == nil:
		msg.Target = &paymentv1.CreateSnapTransactionRequest_BookingId{BookingId: req.BookingID.String()}
		return msg, tokens.Booking, nil
	case req.BookingID == nil && req.ConsultationID != nil && req.AmbulanceRequestID == nil:
		msg.Target = &paymentv1.CreateSnapTransactionRequest_ConsultationId{ConsultationId: req.ConsultationID.String()}
		return msg, tokens.Consultation, nil
	case req.BookingID == nil && req.ConsultationID == nil && req.AmbulanceRequestID != nil:
		msg.Target = &paymentv1.CreateSnapTransactionRequest_AmbulanceRequestId{AmbulanceRequestId: req.AmbulanceRequestID.String()}
		return msg, tokens.Ambulance, nil
	default:
		return nil, "", paymentcontract.ErrValidation
	}
}

func clientError(err error) error {
	switch status.Code(err) {
	case codes.InvalidArgument:
		return paymentcontract.ErrValidation
	case codes.FailedPrecondition:
		return paymentcontract.ErrOrderNotBillable
	default:
		return paymentcontract.ErrSnapUnavailable
	}
}
