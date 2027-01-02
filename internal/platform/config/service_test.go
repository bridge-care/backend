package config

import (
	"strings"
	"testing"
)

func TestStandaloneServiceConfiguration(t *testing.T) {
	t.Setenv("APP_ENV", "production")
	for _, key := range []string{"DATABASE_URL", "NATS_URL", "REDIS_URL", "IDENTITY_JWKS_URL", "HTTP_HOST", "HTTP_PORT", "SMTP_HOST", "SMTP_FROM_EMAIL"} {
		t.Setenv(key, "")
	}
	t.Setenv("DATABASE_URL", "postgres://service.invalid/bridgecare")
	t.Setenv("JWT_SIGNING_KEY", "irrelevant")
	t.Setenv("MIDTRANS_SERVER_KEY", "irrelevant")
	if _, err := LoadService("notification", "28489"); err == nil || !strings.Contains(err.Error(), "NATS_URL") {
		t.Fatalf("missing NATS: %v", err)
	}
	t.Setenv("NATS_URL", "nats://broker.invalid:4222")
	cfg, err := LoadService("notification", "28489")
	if err != nil || cfg.RedisURL != "" || cfg.HTTPHost != "127.0.0.1" || cfg.HTTPPort != "28489" {
		t.Fatalf("notification defaults: %v", err)
	}
	if _, err := LoadService("reporting", "28490"); err == nil || !strings.Contains(err.Error(), "REDIS_URL") {
		t.Fatalf("missing Redis: %v", err)
	}
	t.Setenv("REDIS_URL", "redis://redis.invalid:28483/0")
	if _, err := LoadService("reporting", "28490"); err == nil || !strings.Contains(err.Error(), "IDENTITY_JWKS_URL") {
		t.Fatalf("missing JWKS: %v", err)
	}
	t.Setenv("IDENTITY_JWKS_URL", "http://identity.invalid/.well-known/jwks.json")
	cfg, err = LoadService("reporting", "28490")
	if err != nil || cfg.HTTPPort != "28490" {
		t.Fatalf("reporting defaults: %v", err)
	}
}

func TestDevelopmentServiceDefaultsToIdentityJWKS(t *testing.T) {
	t.Setenv("APP_ENV", "development")
	t.Setenv("DATABASE_URL", "postgres://service.invalid/bridgecare")
	t.Setenv("NATS_URL", "nats://broker.invalid:4222")
	t.Setenv("REDIS_URL", "")
	t.Setenv("IDENTITY_JWKS_URL", "")
	cfg, err := LoadService("reporting", "28490")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.IdentityJWKSURL != "http://127.0.0.1:28496/.well-known/jwks.json" {
		t.Fatalf("unexpected default JWKS URL: %s", cfg.IdentityJWKSURL)
	}
}

func TestStandaloneSMTPValidation(t *testing.T) {
	t.Setenv("APP_ENV", "test")
	t.Setenv("DATABASE_URL", "postgres://service.invalid/bridgecare")
	t.Setenv("NATS_URL", "nats://broker.invalid:4222")
	t.Setenv("SMTP_HOST", "smtp.invalid")
	for _, tc := range []struct{ name, port, from, user, password, want string }{
		{"malformed", "not-a-number", "sender@example.test", "", "", "SMTP_PORT"},
		{"unset", "", "sender@example.test", "", "", "SMTP_PORT"},
		{"zero", "0", "sender@example.test", "", "", "SMTP_PORT"},
		{"overflow", "65536", "sender@example.test", "", "", "SMTP_PORT"},
		{"sender", "65535", "", "", "", "SMTP_FROM_EMAIL"},
		{"invalid sender", "65535", "not-an-address", "", "", "SMTP_FROM_EMAIL"},
		{"user without password", "1", "sender@example.test", "alice", "", "SMTP_PASSWORD"},
		{"password without user", "1", "sender@example.test", "", "private-value", "SMTP_USER"},
		{"valid", "65535", "sender@example.test", "alice", "private-value", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SMTP_PORT", tc.port)
			t.Setenv("SMTP_FROM_EMAIL", tc.from)
			t.Setenv("SMTP_USER", tc.user)
			t.Setenv("SMTP_PASSWORD", tc.password)
			_, err := LoadService("notification", "28489")
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "private-value") {
				t.Fatalf("want %s without value, got %v", tc.want, err)
			}
		})
	}
}

func TestStandaloneSMTPRejectsInvalidHeadersAndHost(t *testing.T) {
	t.Setenv("APP_ENV", "production")
	t.Setenv("DATABASE_URL", "postgres://service.invalid/bridgecare")
	t.Setenv("NATS_URL", "nats://broker.invalid:4222")
	t.Setenv("SMTP_PORT", "2525")
	t.Setenv("SMTP_USER", "")
	t.Setenv("SMTP_PASSWORD", "")
	for _, tc := range []struct{ name, host, from, nameHeader, want string }{
		{"host with scheme", "smtp://smtp.invalid", "sender@example.test", "Bridge Care", "SMTP_HOST"},
		{"host with port", "smtp.invalid:2525", "sender@example.test", "Bridge Care", "SMTP_HOST"},
		{"IPv6 with port", "[::1]:2525", "sender@example.test", "Bridge Care", "SMTP_HOST"},
		{"sender name CR", "smtp.invalid", "sender@example.test", "Bridge\rCare", "SMTP_FROM_NAME"},
		{"sender name LF", "smtp.invalid", "sender@example.test", "Bridge\nCare", "SMTP_FROM_NAME"},
		{"sender address CR", "smtp.invalid", "sender@example.test\r", "Bridge Care", "SMTP_FROM_EMAIL"},
		{"sender address LF", "smtp.invalid", "sender@example.test\n", "Bridge Care", "SMTP_FROM_EMAIL"},
		{"disabled sender header", "", "sender@example.test\n", "Bridge Care", "SMTP_FROM_EMAIL"},
		{"IPv6 host", "::1", "sender@example.test", "Bridge Care", ""},
		{"plain host", "smtp.invalid", "sender@example.test", "Bridge Care", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SMTP_HOST", tc.host)
			t.Setenv("SMTP_FROM_EMAIL", tc.from)
			t.Setenv("SMTP_FROM_NAME", tc.nameHeader)
			_, err := LoadService("notification", "28489")
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %s rejection, got %v", tc.want, err)
			}
		})
	}
}
