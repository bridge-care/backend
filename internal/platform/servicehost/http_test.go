package servicehost

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/go-chi/chi/v5"
	"github.com/redis/go-redis/v9"
)

func TestRouterRateLimitsForwardedClientsSeparately(t *testing.T) {
	cache := redis.NewClient(&redis.Options{})
	t.Cleanup(func() { _ = cache.Close() })
	cache.AddHook(&rateBucketHook{counts: make(map[string]int64)})
	router := Router(Module{
		TrustedProxies: []netip.Prefix{netip.MustParsePrefix("10.0.0.1/32")},
		Routes: func(r chi.Router) {
			r.Get("/limited", func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			})
		},
	}, false, nil, middleware.RateLimit(cache, middleware.RateLimitConfig{Name: "clientip", Limit: 1}))
	for _, tc := range []struct {
		ip   string
		want int
	}{
		{"192.0.2.1", http.StatusNoContent},
		{"192.0.2.1", http.StatusTooManyRequests},
		{"192.0.2.2", http.StatusNoContent},
		{"192.0.2.2", http.StatusTooManyRequests},
	} {
		req := httptest.NewRequest(http.MethodGet, "/limited", nil)
		req.RemoteAddr = "10.0.0.1:1234"
		req.Header.Set("X-Forwarded-For", tc.ip)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("client %s: got status %d, want %d", tc.ip, rec.Code, tc.want)
		}
	}
}

type rateBucketHook struct {
	counts map[string]int64
}

func (*rateBucketHook) DialHook(next redis.DialHook) redis.DialHook { return next }

func (*rateBucketHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

func (h *rateBucketHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, command redis.Cmder) error {
		if command.Name() != "evalsha" {
			return next(ctx, command)
		}
		key := fmt.Sprint(command.Args()[3])
		h.counts[key]++
		result, ok := command.(*redis.Cmd)
		if !ok {
			return fmt.Errorf("unexpected command type %T", command)
		}
		result.SetVal([]any{h.counts[key], int64(60)})
		return nil
	}
}
