package config

import "testing"

func TestLoadAmbulanceService(t *testing.T) {
	t.Setenv("APP_ENV", "production")
	t.Setenv("HTTP_PORT", "")
	t.Setenv("DATABASE_URL", "postgres://ambulance")
	t.Setenv("NATS_URL", "nats://broker.test")
	t.Setenv("REDIS_URL", "redis://cache.test")
	t.Setenv("IDENTITY_JWKS_URL", "https://identity.test/.well-known/jwks.json")
	t.Setenv("PAYMENT_GRPC_ADDR", "payment.test:28492")
	t.Setenv("PAYMENT_AMBULANCE_TOKEN", "ambulance-token")
	t.Setenv("PAYMENT_BOOKING_TOKEN", "bad token")
	t.Setenv("PAYMENT_CONSULTATION_TOKEN", "bad token")
	t.Setenv("MIDTRANS_SERVER_KEY", "unused-key")
	t.Setenv("CORS_ALLOWED_ORIGINS", "https://app.bridgecare.test")
	cfg, err := LoadService("ambulance", "28493")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HTTPPort != "28493" || cfg.PaymentGRPCAddr != "payment.test:28492" || cfg.PaymentTokens != (PaymentTokens{Ambulance: "ambulance-token"}) || cfg.MidtransServerKey != "" {
		t.Fatal("ambulance did not load only its own payment configuration")
	}
	if len(cfg.AllowedOrigins) != 1 || cfg.AllowedOrigins[0] != "https://app.bridgecare.test" {
		t.Fatal("ambulance did not load WebSocket origins")
	}
	for _, tc := range []struct{ key, value string }{
		{"PAYMENT_GRPC_ADDR", ""}, {"PAYMENT_GRPC_ADDR", "payment.test:65536"},
		{"PAYMENT_AMBULANCE_TOKEN", ""}, {"PAYMENT_AMBULANCE_TOKEN", "bad token"},
		{"REDIS_URL", ""}, {"CORS_ALLOWED_ORIGINS", "*"},
	} {
		t.Run(tc.key+tc.value, func(t *testing.T) {
			t.Setenv(tc.key, tc.value)
			if _, err := LoadService("ambulance", "28493"); err == nil {
				t.Fatal("invalid configuration accepted")
			}
		})
	}
}
