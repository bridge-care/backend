package config

import "testing"

func TestLoadIdentityService(t *testing.T) {
	t.Setenv("APP_ENV", "production")
	t.Setenv("HTTP_HOST", "")
	t.Setenv("HTTP_PORT", "")
	t.Setenv("DATABASE_URL", "postgres://identity")
	t.Setenv("NATS_URL", "nats://127.0.0.1:28484")
	t.Setenv("REDIS_URL", "redis://127.0.0.1:28483/0")
	t.Setenv("UPLOADS_DIR", "./custom-uploads")
	t.Setenv("CORS_ALLOWED_ORIGINS", "https://bridge.example")
	t.Setenv("IDENTITY_JWKS_URL", ":invalid")
	t.Setenv("PAYMENT_GRPC_ADDR", ":invalid")
	t.Setenv("PAYMENT_BOOKING_TOKEN", "invalid token")
	cfg, err := LoadService("identity", "28496")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HTTPHost != "127.0.0.1" || cfg.HTTPPort != "28496" || !cfg.CookieSecure || cfg.UploadsDir != "./custom-uploads" || cfg.IdentityJWKSURL != "" || cfg.PaymentGRPCAddr != "" || cfg.PaymentTokens != (PaymentTokens{}) {
		t.Fatal("unexpected identity service configuration")
	}
	t.Setenv("REDIS_URL", "")
	if _, err := LoadService("identity", "28496"); err == nil {
		t.Fatal("identity production accepted missing Redis")
	}
}

func TestLoadIdentitySwaggerEnabled(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://identity")
	t.Setenv("NATS_URL", "nats://127.0.0.1:28484")
	t.Setenv("REDIS_URL", "redis://127.0.0.1:28483/0")
	t.Setenv("CORS_ALLOWED_ORIGINS", "https://bridge.example")

	for _, tc := range []struct {
		name, env, setting string
		want               bool
	}{
		{name: "default environment", want: true},
		{name: "development", env: " Development ", want: true},
		{name: "test", env: "test"},
		{name: "production", env: "production"},
		{name: "explicit enable", env: "production", setting: "true", want: true},
		{name: "explicit disable", env: "development", setting: "false"},
		{name: "invalid setting", env: "development", setting: "invalid", want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("APP_ENV", tc.env)
			t.Setenv("SWAGGER_ENABLED", tc.setting)
			cfg, err := LoadService("identity", "28496")
			if err != nil {
				t.Fatal(err)
			}
			if cfg.SwaggerEnabled != tc.want {
				t.Fatalf("SwaggerEnabled = %t, want %t", cfg.SwaggerEnabled, tc.want)
			}
		})
	}
}
