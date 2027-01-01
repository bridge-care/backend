package servicehost

import (
	"net/http"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/bridge-care/backend/internal/contracts/payment"
	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/platform/paymentclient"
)

func OrderIdempotency(auth func(http.Handler) http.Handler, cache *redis.Client, path string) func(http.Handler) http.Handler {
	idem := middleware.Idempotency(cache, 24*time.Hour)
	return func(next http.Handler) http.Handler {
		create := idem(next)
		return auth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost && r.URL.Path == path {
				create.ServeHTTP(w, r)
				return
			}
			next.ServeHTTP(w, r)
		}))
	}
}

func PaymentStart(cfg *config.Config, initiator *payment.Initiator) func() (func(), error) {
	if *initiator != nil {
		return nil
	}
	return func() (func(), error) {
		client, err := paymentclient.New(cfg.PaymentGRPCAddr, cfg.PaymentTokens)
		if err != nil {
			return nil, err
		}
		*initiator = client
		return func() { _ = client.Close() }, nil
	}
}
