package config

import "testing"

func TestLoadPaymentService(t *testing.T) {
	t.Setenv("APP_ENV", "test")
	t.Setenv("DATABASE_URL", "postgres://payment")
	t.Setenv("NATS_URL", "nats://example.test")
	t.Setenv("MIDTRANS_SERVER_KEY", "synthetic-key")
	cfg, err := LoadService("payment", "28491")
	if err != nil || cfg.MidtransServerKey != "synthetic-key" || cfg.RedisURL == "" || cfg.IdentityJWKSURL == "" {
		t.Fatalf("payment service configuration not loaded: %v", err)
	}
}

func TestPaymentServiceRejectsMissingAndSharedProductionTokens(t *testing.T) {
	t.Setenv("APP_ENV", "production")
	t.Setenv("DATABASE_URL", "postgres://payment")
	t.Setenv("NATS_URL", "nats://example.test")
	t.Setenv("REDIS_URL", "redis://example.test")
	t.Setenv("IDENTITY_JWKS_URL", "http://identity.test/.well-known/jwks.json")
	t.Setenv("PAYMENT_BOOKING_TOKEN", "")
	t.Setenv("PAYMENT_CONSULTATION_TOKEN", "consultation-token")
	t.Setenv("PAYMENT_AMBULANCE_TOKEN", "ambulance-token")
	if _, err := LoadService("payment", "28491"); err == nil {
		t.Fatal("production started with an empty token")
	}
	t.Setenv("PAYMENT_BOOKING_TOKEN", "consultation-token")
	if _, err := LoadService("payment", "28491"); err == nil {
		t.Fatal("production started with a token shared across callers")
	}
	t.Setenv("PAYMENT_BOOKING_TOKEN", "booking-token")
	if _, err := LoadService("payment", "28491"); err != nil {
		t.Fatal(err)
	}
}
