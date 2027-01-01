package identity

import (
	"net/http"
	"time"

	"github.com/bridge-care/backend/internal/platform/middleware"
	goredis "github.com/redis/go-redis/v9"
)

func rateLimit(redisClient *goredis.Client) func(http.Handler) http.Handler {
	loginRL := middleware.RateLimit(redisClient, middleware.RateLimitConfig{Name: "auth-login", Limit: 20, Window: time.Minute, ByMail: true})
	registerRL := middleware.RateLimit(redisClient, middleware.RateLimitConfig{Name: "auth-register", Limit: 10, Window: time.Minute})
	refreshRL := middleware.RateLimit(redisClient, middleware.RateLimitConfig{Name: "auth-refresh", Limit: 30, Window: time.Minute})
	uploadRL := middleware.RateLimit(redisClient, middleware.RateLimitConfig{Name: "upload", Limit: 20, Window: time.Minute})
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				switch r.URL.Path {
				case "/api/v1/auth/login":
					loginRL(next).ServeHTTP(w, r)
					return
				case "/api/v1/auth/register/patient", "/api/v1/auth/register/provider":
					registerRL(next).ServeHTTP(w, r)
					return
				case "/api/v1/auth/refresh":
					refreshRL(next).ServeHTTP(w, r)
					return
				case "/api/v1/uploads/documents":
					uploadRL(next).ServeHTTP(w, r)
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}
