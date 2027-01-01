package token

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"
)

const (
	JWKSPath          = "/.well-known/jwks.json"
	minReloadInterval = 30 * time.Second
	jwksFreshFor      = 5 * time.Minute
	jwksMaxAge        = 15 * time.Minute
	maxJWKSBytes      = 64 << 10
)

type jwk struct {
	KeyType string `json:"kty"`
	Curve   string `json:"crv"`
	Use     string `json:"use"`
	Alg     string `json:"alg"`
	ID      string `json:"kid"`
	X       string `json:"x"`
}

type jwks struct {
	Keys []jwk `json:"keys"`
}

func NewJWKSHandler(public ed25519.PublicKey) http.HandlerFunc {
	key := jwk{KeyType: "OKP", Curve: "Ed25519", Use: "sig", Alg: "EdDSA", ID: keyID(public), X: base64.RawURLEncoding.EncodeToString(public)}
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "public, max-age=300")
		_ = json.NewEncoder(w).Encode(jwks{Keys: []jwk{key}})
	}
}

type JWKSVerifier struct {
	url    string
	client http.Client

	mu          sync.Mutex
	keys        map[string]ed25519.PublicKey
	lastAttempt time.Time
	lastSuccess time.Time
	retryAfter  time.Duration
	loading     chan struct{}
}

func NewJWKSVerifier(url string) *JWKSVerifier {
	return &JWKSVerifier{url: url, client: http.Client{Timeout: 5 * time.Second}}
}

func (v *JWKSVerifier) Verify(ctx context.Context, raw, expectedType string) (*Claims, error) {
	return lookupVerifier(v.lookup).Verify(ctx, raw, expectedType)
}

func (v *JWKSVerifier) lookup(ctx context.Context, kid string) (ed25519.PublicKey, error) {
	v.mu.Lock()
	now := time.Now()
	key := v.keys[kid]
	age := now.Sub(v.lastSuccess)
	loading := v.loading
	if loading == nil && (key == nil || age >= jwksFreshFor) && now.Sub(v.lastAttempt) >= v.retryAfter {
		loading = make(chan struct{})
		v.loading = loading
		go v.reload(context.WithoutCancel(ctx))
	}
	v.mu.Unlock()
	if key != nil && age < jwksMaxAge {
		return key, nil
	}
	if loading == nil {
		return nil, errUnknownKey
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-loading:
		return v.cached(kid)
	}
}

func (v *JWKSVerifier) reload(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	keys, err := v.fetch(ctx)
	v.mu.Lock()
	defer v.mu.Unlock()
	v.lastAttempt = time.Now()
	v.retryAfter = 2 * time.Second
	if err == nil {
		v.keys = keys
		v.lastSuccess = v.lastAttempt
		v.retryAfter = minReloadInterval
	}
	close(v.loading)
	v.loading = nil
}

func (v *JWKSVerifier) cached(kid string) (ed25519.PublicKey, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if key := v.keys[kid]; key != nil && time.Since(v.lastSuccess) < jwksMaxAge {
		return key, nil
	}
	return nil, errUnknownKey
}

func (v *JWKSVerifier) fetch(ctx context.Context) (map[string]ed25519.PublicKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.url, nil)
	if err != nil {
		return nil, fmt.Errorf("create JWKS request: %w", err)
	}
	res, err := v.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch JWKS: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch JWKS: HTTP %d", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxJWKSBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read JWKS: %w", err)
	}
	if len(body) > maxJWKSBytes {
		return nil, errors.New("JWKS response exceeds size limit")
	}
	return decodeJWKS(body)
}

func decodeJWKS(body []byte) (map[string]ed25519.PublicKey, error) {
	var set jwks
	if err := json.Unmarshal(body, &set); err != nil {
		return nil, fmt.Errorf("decode JWKS: %w", err)
	}
	if set.Keys == nil {
		return nil, errors.New("missing keys in JWKS")
	}
	keys := make(map[string]ed25519.PublicKey, len(set.Keys))
	for _, key := range set.Keys {
		if key.KeyType != "OKP" || key.Curve != "Ed25519" || key.Use != "sig" || key.Alg != "EdDSA" {
			continue
		}
		public, err := base64.RawURLEncoding.Strict().DecodeString(key.X)
		if err != nil || len(public) != ed25519.PublicKeySize || key.ID == "" || keys[key.ID] != nil {
			return nil, errors.New("invalid Ed25519 key in JWKS")
		}
		keys[key.ID] = ed25519.PublicKey(public)
	}
	return keys, nil
}
