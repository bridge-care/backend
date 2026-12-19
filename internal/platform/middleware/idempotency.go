package middleware

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/bridge-care/backend/internal/platform/response"
)

const (
	idempotencyHeaderName   = "Idempotency-Key"
	idempotencyInFlightPref = "IN_FLIGHT:"
	idempotencyInFlightTTL  = 2 * time.Minute
	maxCachedResponseBytes  = 1 << 20
)

var validIdempotencyKeyRegex = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

var deleteIfMatchScript = goredis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
	return redis.call("DEL", KEYS[1])
end
return 0
`)

type idempotencyRecord struct {
	BodyHash    string `json:"body_hash"`
	StatusCode  int    `json:"status_code"`
	ContentType string `json:"content_type"`
	Body        []byte `json:"body"`
}

type captureResponseWriter struct {
	http.ResponseWriter
	statusCode int
	buf        bytes.Buffer
	overflow   bool
}

func (c *captureResponseWriter) WriteHeader(code int) {
	c.statusCode = code
	c.ResponseWriter.WriteHeader(code)
}

func (c *captureResponseWriter) Write(p []byte) (int, error) {
	if c.statusCode == 0 {
		c.statusCode = http.StatusOK
	}
	if !c.overflow {
		if c.buf.Len()+len(p) <= maxCachedResponseBytes {
			c.buf.Write(p)
		} else {
			c.overflow = true
		}
	}
	return c.ResponseWriter.Write(p)
}

func Idempotency(redisClient *goredis.Client, ttl time.Duration) func(http.Handler) http.Handler {
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rawKey := strings.TrimSpace(r.Header.Get(idempotencyHeaderName))
			if redisClient == nil || r.Method != http.MethodPost || rawKey == "" {
				next.ServeHTTP(w, r)
				return
			}
			if !validIdempotencyKeyRegex.MatchString(rawKey) {
				response.Error(w, http.StatusBadRequest, "INVALID_IDEMPOTENCY_KEY", "Idempotency-Key format is invalid", nil)
				return
			}
			bodyBytes, err := readAndRestoreBody(r)
			if err != nil {
				response.Error(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "Request body exceeds allowed size", nil)
				return
			}
			bodyHash := sha256Hex(bodyBytes)
			redisKey := buildIdempotencyKey(r, rawKey)
			inFlightVal := idempotencyInFlightPref + bodyHash

			acquired, err := redisClient.SetNX(r.Context(), redisKey, inFlightVal, idempotencyInFlightTTL).Result()
			if err != nil {
				response.Error(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Idempotency store unavailable", nil)
				return
			}
			if !acquired {
				replayIdempotency(w, r, redisClient, redisKey, bodyHash)
				return
			}

			rec := &captureResponseWriter{ResponseWriter: w, statusCode: http.StatusOK}
			next.ServeHTTP(rec, r)
			finalizeIdempotency(r, redisClient, redisKey, inFlightVal, bodyHash, rec, ttl)
		})
	}
}

func buildIdempotencyKey(r *http.Request, rawKey string) string {
	userID := "anon"
	if claims, ok := GetUserClaims(r.Context()); ok && claims.UserID != "" {
		userID = claims.UserID
	}
	return "idem:" + userID + ":" + r.Method + ":" + r.URL.Path + ":" + rawKey
}

func readAndRestoreBody(r *http.Request) ([]byte, error) {
	if r.Body == nil {
		return nil, nil
	}
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	r.Body = io.NopCloser(bytes.NewReader(data))
	return data, nil
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func replayIdempotency(w http.ResponseWriter, r *http.Request, redisClient *goredis.Client, redisKey, bodyHash string) {
	raw, err := redisClient.Get(r.Context(), redisKey).Result()
	if err != nil {
		response.Error(w, http.StatusConflict, "IDEMPOTENCY_CONFLICT", "Request with this Idempotency-Key is in progress", nil)
		return
	}
	if strings.HasPrefix(raw, idempotencyInFlightPref) {
		response.Error(w, http.StatusConflict, "IDEMPOTENCY_CONFLICT", "Request with this Idempotency-Key is already being processed", nil)
		return
	}
	var stored idempotencyRecord
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		response.Error(w, http.StatusConflict, "IDEMPOTENCY_CONFLICT", "Unable to replay previous response", nil)
		return
	}
	if stored.BodyHash != bodyHash {
		response.Error(w, http.StatusUnprocessableEntity, "IDEMPOTENCY_PAYLOAD_MISMATCH", "Idempotency-Key was already used with a different request payload", nil)
		return
	}
	if stored.ContentType != "" {
		w.Header().Set("Content-Type", stored.ContentType)
	}
	w.Header().Set("X-Idempotency-Replayed", "true")
	w.WriteHeader(stored.StatusCode)
	_, _ = w.Write(stored.Body)
}

func finalizeIdempotency(r *http.Request, redisClient *goredis.Client, redisKey, inFlightVal, bodyHash string, rec *captureResponseWriter, ttl time.Duration) {
	if rec.statusCode >= http.StatusInternalServerError || rec.overflow {
		_ = deleteIfMatchScript.Run(r.Context(), redisClient, []string{redisKey}, inFlightVal).Err()
		return
	}
	stored, err := json.Marshal(idempotencyRecord{
		BodyHash:    bodyHash,
		StatusCode:  rec.statusCode,
		ContentType: rec.Header().Get("Content-Type"),
		Body:        rec.buf.Bytes(),
	})
	if err != nil {
		_ = deleteIfMatchScript.Run(r.Context(), redisClient, []string{redisKey}, inFlightVal).Err()
		return
	}
	_ = redisClient.Set(r.Context(), redisKey, stored, ttl).Err()
}
