package token

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func testSigner(t *testing.T, fill byte) *Signer {
	t.Helper()
	seed := base64.StdEncoding.EncodeToString([]byte(strings.Repeat(string(fill), ed25519.SeedSize)))
	s, err := NewSigner(seed, false)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func testClaims() Claims {
	return Claims{TokenType: Access, RegisteredClaims: jwt.RegisteredClaims{
		ID: "jti", Issuer: Issuer, ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
	}}
}

func signedAccess(t *testing.T, s *Signer) string {
	t.Helper()
	raw, err := s.Sign(testClaims())
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestVerifyRejectsInvalidTokens(t *testing.T) {
	s := testSigner(t, 'a')
	foreign := testSigner(t, 'b')
	cases := []struct {
		name string
		edit func(*Claims, *jwt.Token) any
	}{
		{"HS256", func(_ *Claims, tok *jwt.Token) any {
			tok.Method, tok.Header["alg"] = jwt.SigningMethodHS256, "HS256"
			return []byte("legacy")
		}},
		{"none", func(_ *Claims, tok *jwt.Token) any {
			tok.Method, tok.Header["alg"] = jwt.SigningMethodNone, "none"
			return jwt.UnsafeAllowNoneSignatureType
		}},
		{"unknown kid", func(_ *Claims, tok *jwt.Token) any { tok.Header["kid"] = "foreign"; return s.private }},
		{"missing kid", func(_ *Claims, tok *jwt.Token) any { delete(tok.Header, "kid"); return s.private }},
		{"foreign key", func(_ *Claims, _ *jwt.Token) any { return foreign.private }},
		{"missing exp", func(c *Claims, _ *jwt.Token) any { c.ExpiresAt = nil; return s.private }},
		{"expired", func(c *Claims, _ *jwt.Token) any {
			c.ExpiresAt = jwt.NewNumericDate(time.Now().Add(-time.Minute))
			return s.private
		}},
		{"wrong iss", func(c *Claims, _ *jwt.Token) any { c.Issuer = "foreign"; return s.private }},
		{"missing iss", func(c *Claims, _ *jwt.Token) any { c.Issuer = ""; return s.private }},
		{"missing jti", func(c *Claims, _ *jwt.Token) any { c.ID = ""; return s.private }},
		{"missing type", func(c *Claims, _ *jwt.Token) any { c.TokenType = ""; return s.private }},
		{"refresh as access", func(c *Claims, _ *jwt.Token) any { c.TokenType = Refresh; return s.private }},
	}
	v := NewLocalVerifier(s.PublicKey())
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			claims := testClaims()
			tok := jwt.NewWithClaims(jwt.SigningMethodEdDSA, &claims)
			tok.Header["kid"] = keyID(s.PublicKey())
			raw, err := tok.SignedString(tc.edit(&claims, tok))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := v.Verify(context.Background(), raw, Access); err == nil {
				t.Fatal("accepted invalid token")
			}
		})
	}
	valid := signedAccess(t, s)
	if _, err := v.Verify(context.Background(), valid, Access); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Verify(context.Background(), valid, Refresh); err == nil {
		t.Fatal("accepted access token as refresh")
	}
}

func TestJWKSHandlerPublishesOnlyPublicKey(t *testing.T) {
	s := testSigner(t, 'a')
	w := httptest.NewRecorder()
	NewJWKSHandler(s.PublicKey()).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "public, max-age=300" {
		t.Fatalf("unexpected response: %d %v", w.Code, w.Header())
	}
	var body struct{ Keys []map[string]string }
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || len(body.Keys) != 1 {
		t.Fatalf("unexpected JWKS: %v, %v", body, err)
	}
	key := body.Keys[0]
	if len(key) != 6 || key["kty"] != "OKP" || key["crv"] != "Ed25519" || key["use"] != "sig" || key["alg"] != "EdDSA" || key["kid"] != keyID(s.PublicKey()) || key["x"] != base64.RawURLEncoding.EncodeToString(s.PublicKey()) {
		t.Fatalf("unexpected key: %v", key)
	}
}

func TestJWKSVerifierConcurrentMissRotationAndOutage(t *testing.T) {
	ctx := context.Background()
	old, next, unknown := testSigner(t, 'a'), testSigner(t, 'b'), testSigner(t, 'c')
	var published atomic.Pointer[Signer]
	published.Store(old)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		NewJWKSHandler(published.Load().PublicKey()).ServeHTTP(w, r)
	}))
	defer server.Close()
	v := NewJWKSVerifier(server.URL)
	oldRaw, nextRaw, unknownRaw := signedAccess(t, old), signedAccess(t, next), signedAccess(t, unknown)
	if _, err := v.Verify(ctx, oldRaw, Access); err != nil {
		t.Fatal(err)
	}
	v.lastAttempt = time.Now().Add(-30 * time.Second)
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			if _, err := v.Verify(ctx, unknownRaw, Access); err == nil {
				t.Error("accepted unknown kid")
			}
		})
	}
	wg.Wait()
	if got := requests.Load(); got != 2 {
		t.Fatalf("got %d requests, want initial fetch and one reload", got)
	}
	published.Store(next)
	v.lastAttempt = time.Now().Add(-30 * time.Second)
	if _, err := v.Verify(ctx, nextRaw, Access); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Verify(ctx, oldRaw, Access); err == nil {
		t.Fatal("accepted removed kid")
	}
	server.Close()
	v.lastAttempt = time.Now().Add(-30 * time.Second)
	if _, err := v.Verify(ctx, unknownRaw, Access); err == nil {
		t.Fatal("accepted unknown kid during outage")
	}
	if _, err := v.Verify(ctx, nextRaw, Access); err != nil {
		t.Fatalf("lost cached key during outage: %v", err)
	}
}

func TestJWKSRefreshSurvivesCallerCancellation(t *testing.T) {
	s := testSigner(t, 'a')
	entered, release := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-release
		NewJWKSHandler(s.PublicKey()).ServeHTTP(w, r)
	}))
	defer server.Close()
	defer func() { close(release) }()
	v := NewJWKSVerifier(server.URL)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	raw := signedAccess(t, s)
	done := make(chan error, 1)
	go func() { _, err := v.Verify(ctx, raw, Access); done <- err }()
	<-entered
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("canceled caller succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("canceled caller did not stop waiting")
	}
	go func() { _, err := v.Verify(context.Background(), raw, Access); done <- err }()
	select {
	case err := <-done:
		t.Fatalf("shared fetch ended before release: %v", err)
	case release <- struct{}{}:
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestJWKSMalformedSetPreservesCacheAndRetriesAfterFailure(t *testing.T) {
	ctx := context.Background()
	old, next := testSigner(t, 'a'), testSigner(t, 'b')
	var published atomic.Pointer[Signer]
	published.Store(old)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if signer := published.Load(); signer != nil {
			NewJWKSHandler(signer.PublicKey()).ServeHTTP(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"keys":null}`))
	}))
	defer server.Close()
	v := NewJWKSVerifier(server.URL)
	oldRaw, nextRaw := signedAccess(t, old), signedAccess(t, next)
	if _, err := v.Verify(ctx, oldRaw, Access); err != nil {
		t.Fatal(err)
	}
	published.Store(nil)
	v.lastAttempt = time.Now().Add(-30 * time.Second)
	if _, err := v.Verify(ctx, nextRaw, Access); err == nil {
		t.Fatal("accepted absent key")
	}
	if _, err := v.Verify(ctx, oldRaw, Access); err != nil {
		t.Fatalf("malformed set discarded cached key: %v", err)
	}
	published.Store(next)
	if _, err := v.Verify(ctx, nextRaw, Access); err == nil {
		t.Fatal("retried immediately after failure")
	}
	v.lastAttempt = time.Now().Add(-2 * time.Second)
	if _, err := v.Verify(ctx, nextRaw, Access); err != nil {
		t.Fatalf("failed fetch blocked retry after two seconds: %v", err)
	}
}

func TestNewSignerRequiresConfiguredSeedOutsideDevAndTest(t *testing.T) {
	for _, raw := range []string{"", "invalid", base64.StdEncoding.EncodeToString(make([]byte, 31))} {
		if _, err := NewSigner(raw, false); err == nil || !strings.Contains(err.Error(), "JWT_SIGNING_KEY") {
			t.Fatalf("expected JWT_SIGNING_KEY error, got %v", err)
		}
	}
	if _, err := NewSigner("", true); err != nil {
		t.Fatal(err)
	}
}

func TestJWKSRefreshesKnownKeyAndBoundsOutage(t *testing.T) {
	signer := testSigner(t, 'a')
	raw := signedAccess(t, signer)
	for _, tc := range []struct {
		name  string
		age   time.Duration
		reply http.HandlerFunc
	}{
		{"removed", 5 * time.Minute, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"keys":[]}`)) }},
		{"outage", 15 * time.Minute, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var fetches atomic.Int32
			reached := make(chan struct{}, 1)
			release := make(chan struct{})
			var releaseOnce sync.Once
			allowResponse := func() { releaseOnce.Do(func() { close(release) }) }
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if fetches.Add(1) == 1 {
					NewJWKSHandler(signer.PublicKey()).ServeHTTP(w, r)
					return
				}
				select {
				case reached <- struct{}{}:
				default:
				}
				if tc.name == "removed" {
					<-release
				}
				tc.reply(w, r)
			}))
			defer server.Close()
			defer allowResponse()
			v := NewJWKSVerifier(server.URL)
			if _, err := v.Verify(t.Context(), raw, Access); err != nil {
				t.Fatal(err)
			}
			v.lastAttempt = time.Now().Add(-tc.age)
			v.lastSuccess = v.lastAttempt
			requestCtx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			_, err := v.Verify(requestCtx, raw, Access)
			if tc.name == "outage" && err == nil {
				t.Fatal("accepted cached key after 15 minutes")
			}
			if tc.name == "removed" && err != nil {
				t.Fatalf("slow refresh blocked verification with a cached key: %v", err)
			}
			select {
			case <-reached:
			case <-time.After(time.Second):
				t.Fatal("known kid did not trigger refresh")
			}
			if fetches.Load() != 2 {
				t.Fatal("expected a single refresh")
			}
			allowResponse()
			deadline := time.After(time.Second)
			for {
				if _, err := v.Verify(t.Context(), raw, Access); err != nil {
					break
				}
				select {
				case <-deadline:
					t.Fatal("accepted removed known key")
				case <-time.After(time.Millisecond):
				}
			}
		})
	}
}

func TestJWKSSharesRefreshAfterIdleHardExpiry(t *testing.T) {
	signer := testSigner(t, 'a')
	raw := signedAccess(t, signer)
	for _, tc := range []struct {
		name      string
		available bool
	}{{"healthy", true}, {"offline", false}} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			reached := make(chan struct{}, 1)
			release := make(chan struct{})
			allow := sync.OnceFunc(func() { close(release) })
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if requests.Add(1) > 1 {
					select {
					case reached <- struct{}{}:
					default:
					}
					<-release
					if !tc.available {
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
				}
				NewJWKSHandler(signer.PublicKey()).ServeHTTP(w, r)
			}))
			defer server.Close()
			defer allow()
			verifier := NewJWKSVerifier(server.URL)
			if _, err := verifier.Verify(t.Context(), raw, Access); err != nil {
				t.Fatal(err)
			}
			verifier.lastSuccess = time.Now().Add(-15*time.Minute - time.Second)
			verifier.lastAttempt = verifier.lastSuccess
			const callers = 12
			start := make(chan struct{})
			done := make(chan error, callers)
			for range callers {
				go func() { <-start; _, err := verifier.Verify(t.Context(), raw, Access); done <- err }()
			}
			close(start)
			select {
			case <-reached:
			case <-time.After(time.Second):
				t.Fatal("refresh did not start")
			}
			allow()
			for range callers {
				select {
				case err := <-done:
					if (err == nil) != tc.available {
						t.Errorf("identity available=%v, got %v", tc.available, err)
					}
				case <-time.After(time.Second):
					t.Fatal("verification did not finish")
				}
			}
			if requests.Load() != 2 {
				t.Fatalf("expected initial fetch and one shared refresh, got %d fetches", requests.Load())
			}
		})
	}
}
