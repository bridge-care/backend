package payment

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/midtrans/midtrans-go"
	"github.com/midtrans/midtrans-go/snap"

	paymentcontract "github.com/bridge-care/backend/internal/contracts/payment"
	"github.com/bridge-care/backend/internal/platform/config"
)

var ErrGatewayNotConfigured = errors.New("midtrans server key is not configured for production")

type SnapGateway interface {
	CreateTransaction(ctx context.Context, req *paymentcontract.CreateSnapTokenRequest) (*paymentcontract.CreateSnapTokenResponse, error)
}

type MidtransSnapGateway struct {
	cfg *config.Config
}

func NewMidtransSnapGateway(cfg *config.Config) *MidtransSnapGateway {
	return &MidtransSnapGateway{cfg: cfg}
}

func (g *MidtransSnapGateway) CreateTransaction(ctx context.Context, req *paymentcontract.CreateSnapTokenRequest) (*paymentcontract.CreateSnapTokenResponse, error) {
	if g.cfg.AppEnv == "test" || strings.TrimSpace(g.cfg.MidtransServerKey) == "" {
		if g.cfg.AppEnv == "production" {
			return nil, ErrGatewayNotConfigured
		}
		return &paymentcontract.CreateSnapTokenResponse{
			OrderID:     req.OrderID,
			Token:       "snap-token-dev-" + req.OrderID,
			RedirectURL: "https://app.sandbox.midtrans.com/snap/v2/vtweb/" + req.OrderID,
		}, nil
	}

	snapClient := snap.Client{}
	env := midtrans.Sandbox
	if g.cfg.MidtransIsProduction {
		env = midtrans.Production
	}
	snapClient.New(g.cfg.MidtransServerKey, env)
	client := midtrans.GetHttpClient(env)
	client.HttpClient = &http.Client{Transport: snapTransport{ctx: ctx}}
	snapClient.HttpClient = client

	snapReq := &snap.Request{
		TransactionDetails: midtrans.TransactionDetails{
			OrderID:  req.OrderID,
			GrossAmt: req.GrossAmount.Round(0).IntPart(),
		},
		Expiry: &snap.ExpiryDetails{Unit: "minute", Duration: expiryMinutes(req)},
		CustomerDetail: &midtrans.CustomerDetails{
			FName: req.Customer.FullName,
			Email: req.Customer.Email,
			Phone: req.Customer.Phone,
		},
	}

	if !req.SnapStartsAt.IsZero() {
		snapReq.Expiry.StartTime = req.SnapStartsAt.Format("2006-01-02 15:04:05 -0700")
	}

	snapResp, err := snapClient.CreateTransaction(snapReq)
	if err != nil || snapResp == nil {
		return nil, fmt.Errorf("create midtrans snap transaction error: %w", err)
	}
	return &paymentcontract.CreateSnapTokenResponse{
		OrderID:     req.OrderID,
		Token:       snapResp.Token,
		RedirectURL: snapResp.RedirectURL,
	}, nil
}

type snapTransport struct {
	ctx context.Context
}

func (t snapTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return http.DefaultTransport.RoundTrip(req.WithContext(t.ctx))
}
