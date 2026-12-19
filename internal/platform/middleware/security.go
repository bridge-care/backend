package middleware

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/bridge-care/backend/internal/platform/response"
)

const maxEmailPeekBytes = 4096

var rateLimitIncrScript = goredis.NewScript(`
local current = redis.call("INCR", KEYS[1])
if current == 1 then
	redis.call("EXPIRE", KEYS[1], tonumber(ARGV[1]))
end
local ttl = redis.call("TTL", KEYS[1])
return {current, ttl}
`)

type RateLimitConfig struct {
	Name   string
	Limit  int64
	Window time.Duration
	ByMail bool
}

func SecurityHeaders(isSecureEnv bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("X-Frame-Options", "DENY")
			h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
			if !strings.HasPrefix(r.URL.Path, "/swagger") {
				h.Set("Content-Security-Policy", "frame-ancestors 'none'")
			}
			if isSecureEnv {
				h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
			}
			next.ServeHTTP(w, r)
		})
	}
}

func MaxJSONBody(maxBytes int64) func(http.Handler) http.Handler {
	if maxBytes <= 0 {
		maxBytes = 1 << 20
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
			if r.Body != nil && !strings.HasPrefix(ct, "multipart/") {
				r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
			}
			next.ServeHTTP(w, r)
		})
	}
}

func RateLimit(redisClient *goredis.Client, cfg RateLimitConfig) func(http.Handler) http.Handler {
	windowSeconds := int64(cfg.Window.Seconds())
	if windowSeconds <= 0 {
		windowSeconds = 60
	}
	limit := cfg.Limit
	if limit <= 0 {
		limit = 20
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if redisClient == nil {
				next.ServeHTTP(w, r)
				return
			}
			ipKey := "rl:" + cfg.Name + ":ip:" + clientRemoteHost(r)
			if blocked, retryAfter, err := checkRateBucket(r, redisClient, ipKey, limit, windowSeconds); err != nil {
				response.Error(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Rate limiter temporarily unavailable", nil)
				return
			} else if blocked {
				writeTooManyRequests(w, retryAfter)
				return
			}

			if cfg.ByMail {
				if mailHash := peekEmailHash(r); mailHash != "" {
					mailKey := "rl:" + cfg.Name + ":email:" + mailHash
					if blocked, retryAfter, err := checkRateBucket(r, redisClient, mailKey, limit, windowSeconds); err != nil {
						response.Error(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Rate limiter temporarily unavailable", nil)
						return
					} else if blocked {
						writeTooManyRequests(w, retryAfter)
						return
					}
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

func checkRateBucket(r *http.Request, redisClient *goredis.Client, key string, limit, windowSeconds int64) (bool, int64, error) {
	vals, err := rateLimitIncrScript.Run(r.Context(), redisClient, []string{key}, windowSeconds).Int64Slice()
	if err != nil || len(vals) < 2 {
		return false, 0, err
	}
	if vals[0] > limit {
		retry := vals[1]
		if retry < 1 {
			retry = windowSeconds
		}
		return true, retry, nil
	}
	return false, 0, nil
}

func writeTooManyRequests(w http.ResponseWriter, retryAfter int64) {
	w.Header().Set("Retry-After", strconv.FormatInt(retryAfter, 10))
	response.Error(w, http.StatusTooManyRequests, "RATE_LIMIT_EXCEEDED", "Too many requests, please try again later", nil)
}

func clientRemoteHost(r *http.Request) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	if trimmed := strings.TrimSpace(r.RemoteAddr); trimmed != "" {
		return trimmed
	}
	return "unknown"
}

func peekEmailHash(r *http.Request) string {
	if r.Body == nil || !strings.Contains(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		return ""
	}
	head, err := io.ReadAll(io.LimitReader(r.Body, maxEmailPeekBytes))
	r.Body = struct {
		io.Reader
		io.Closer
	}{
		Reader: io.MultiReader(bytes.NewReader(head), r.Body),
		Closer: r.Body,
	}
	if err != nil || len(head) == 0 {
		return ""
	}
	var payload struct {
		Email string `json:"email"`
	}
	if err := json.Unmarshal(head, &payload); err != nil {
		return ""
	}
	normalized := strings.ToLower(strings.TrimSpace(payload.Email))
	if normalized == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:16])
}
