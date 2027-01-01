package paymentclient

import (
	"errors"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	paymentcontract "github.com/bridge-care/backend/internal/contracts/payment"
)

func TestPaymentRPCErrorMapping(t *testing.T) {
	for _, tc := range []struct {
		code codes.Code
		want error
	}{
		{codes.InvalidArgument, paymentcontract.ErrValidation},
		{codes.FailedPrecondition, paymentcontract.ErrOrderNotBillable},
		{codes.Unavailable, paymentcontract.ErrSnapUnavailable},
		{codes.DeadlineExceeded, paymentcontract.ErrSnapUnavailable},
	} {
		t.Run(tc.code.String(), func(t *testing.T) {
			if got := clientError(status.Error(tc.code, "do not propagate")); !errors.Is(got, tc.want) || got.Error() != tc.want.Error() {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}
