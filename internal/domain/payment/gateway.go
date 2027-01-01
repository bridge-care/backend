package payment

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/midtrans/midtrans-go"
	"github.com/midtrans/midtrans-go/snap"

	"github.com/bridge-care/backend/internal/platform/config"
)

var ErrGatewayNotConfigured = errors.New("midtrans server key is not configured for production")

type SnapGateway interface {
	CreateTransaction(ctx context.Context, req *CreateSnapTokenRequest) (*CreateSnapTokenResponse, error)
}

type MidtransSnapGateway struct {
	cfg *config.Config
}

func NewMidtransSnapGateway(cfg *config.Config) *MidtransSnapGateway {
	return &MidtransSnapGateway{cfg: cfg}
}

func (g *MidtransSnapGateway) CreateTransaction(_ context.Context, req *CreateSnapTokenRequest) (*CreateSnapTokenResponse, error) {
	if strings.TrimSpace(g.cfg.MidtransServerKey) == "" {
		if g.cfg.AppEnv == "production" {
			return nil, ErrGatewayNotConfigured
		}
		return &CreateSnapTokenResponse{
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

	snapReq := &snap.Request{
		TransactionDetails: midtrans.TransactionDetails{
			OrderID:  req.OrderID,
			GrossAmt: req.GrossAmount.Round(0).IntPart(),
		},
		Expiry: &snap.ExpiryDetails{Unit: "minute", Duration: req.expiryMinutes()},
		CustomerDetail: &midtrans.CustomerDetails{
			FName: req.Customer.FullName,
			Email: req.Customer.Email,
			Phone: req.Customer.Phone,
		},
	}

	if !req.snapStartsAt.IsZero() {
		snapReq.Expiry.StartTime = req.snapStartsAt.Format("2006-01-02 15:04:05 -0700")
	}

	snapResp, err := snapClient.CreateTransaction(snapReq)
	if err != nil || snapResp == nil {
		return nil, fmt.Errorf("create midtrans snap transaction error: %w", err)
	}
	return &CreateSnapTokenResponse{
		OrderID:     req.OrderID,
		Token:       snapResp.Token,
		RedirectURL: snapResp.RedirectURL,
	}, nil
}
