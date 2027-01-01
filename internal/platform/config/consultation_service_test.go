package config

import "testing"

func TestLoadConsultationService(t *testing.T) {
	t.Setenv("APP_ENV", "production")
	t.Setenv("HTTP_PORT", "")
	t.Setenv("DATABASE_URL", "postgres://consultation")
	t.Setenv("NATS_URL", "nats://127.0.0.1:28484")
	t.Setenv("REDIS_URL", "redis://127.0.0.1:28483/0")
	t.Setenv("IDENTITY_JWKS_URL", "http://127.0.0.1:28480/.well-known/jwks.json")
	t.Setenv("CORS_ALLOWED_ORIGINS", "https://bridge.example")
	t.Setenv("PAYMENT_GRPC_ADDR", "127.0.0.1:28492")
	t.Setenv("PAYMENT_CONSULTATION_TOKEN", "consultation-token")
	t.Setenv("PAYMENT_BOOKING_TOKEN", "invalid token")
	t.Setenv("PAYMENT_AMBULANCE_TOKEN", "invalid token")
	t.Setenv("MIDTRANS_SERVER_KEY", "unused")
	cfg, err := LoadService("consultation", "28494")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HTTPPort != "28494" || cfg.PaymentTokens != (PaymentTokens{Consultation: "consultation-token"}) || cfg.MidtransServerKey != "" {
		t.Fatal("unexpected consultation service configuration")
	}
	for _, key := range []string{"PAYMENT_GRPC_ADDR", "PAYMENT_CONSULTATION_TOKEN", "REDIS_URL", "IDENTITY_JWKS_URL"} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, "")
			if _, err := LoadService("consultation", "28494"); err == nil {
				t.Fatalf("missing %s was accepted", key)
			}
		})
	}
	t.Setenv("PAYMENT_CONSULTATION_TOKEN", "invalid token")
	if _, err := LoadService("consultation", "28494"); err == nil {
		t.Fatal("invalid consultation token was accepted")
	}
}
