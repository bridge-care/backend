package config

import (
	"strings"
	"testing"
)

func TestConfigRequiresDatabaseURL(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	for _, env := range []string{"development", "test", "production"} {
		t.Setenv("APP_ENV", env)
		if _, err := LoadService("identity", "28496"); err == nil || !strings.Contains(err.Error(), "DATABASE_URL") {
			t.Errorf("%s: expected DATABASE_URL error, got %v", env, err)
		}
	}
}

func TestIdentityConfigDefaults(t *testing.T) {
	for _, key := range []string{"APP_ENV", "HTTP_HOST", "HTTP_PORT", "REDIS_URL", "CORS_ALLOWED_ORIGINS", "JWT_EXPIRY_MINUTES", "REFRESH_TOKEN_EXPIRY_DAYS", "UPLOADS_DIR", "JWT_SIGNING_KEY"} {
		t.Setenv(key, "")
	}
	t.Setenv("DATABASE_URL", "postgres://identity")
	t.Setenv("NATS_URL", "nats://broker.invalid:4222")

	cfg, err := LoadService("identity", "28496")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HTTPHost != "127.0.0.1" || cfg.HTTPPort != "28496" || cfg.RedisURL != "redis://127.0.0.1:28483/0" || cfg.UploadsDir != "./uploads" {
		t.Fatal("unexpected identity network or upload defaults")
	}
	if cfg.JWTExpiryMinutes != 15 || cfg.RefreshTokenExpiryDays != 7 || cfg.JWTSigningKey != "" {
		t.Fatal("unexpected identity authentication defaults")
	}
	if len(cfg.AllowedOrigins) != 4 || cfg.AllowedOrigins[0] != "http://127.0.0.1:28481" || cfg.AllowedOrigins[2] != "http://127.0.0.1:28488" {
		t.Fatalf("unexpected default AllowedOrigins: %v", cfg.AllowedOrigins)
	}
}

func TestIdentityConfigCustomEnv(t *testing.T) {
	t.Setenv("APP_ENV", "staging")
	t.Setenv("DATABASE_URL", "postgres://identity")
	t.Setenv("REDIS_URL", "redis://127.0.0.1:28483/0")
	t.Setenv("HTTP_HOST", "0.0.0.0")
	t.Setenv("HTTP_PORT", "28490")
	t.Setenv("SWAGGER_ENABLED", "")
	t.Setenv("COOKIE_SECURE", "")
	t.Setenv("JWT_EXPIRY_MINUTES", "30")
	t.Setenv("REFRESH_TOKEN_EXPIRY_DAYS", "14")
	t.Setenv("JWT_SIGNING_KEY", "configured-seed")
	t.Setenv("NATS_URL", " nats://127.0.0.1:28486 ")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "http://127.0.0.1:28487/v1/traces")
	t.Setenv("CORS_ALLOWED_ORIGINS", " http://127.0.0.1:28481 , https://app.bridgecare.id ")
	t.Setenv("UPLOADS_DIR", "/tmp/uploads")

	cfg, err := LoadService("identity", "28496")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HTTPHost != "0.0.0.0" || cfg.HTTPPort != "28490" || cfg.UploadsDir != "/tmp/uploads" {
		t.Fatal("unexpected identity network or upload configuration")
	}
	if cfg.JWTExpiryMinutes != 30 || cfg.RefreshTokenExpiryDays != 14 || cfg.JWTSigningKey != "configured-seed" {
		t.Fatal("unexpected identity authentication configuration")
	}
	if cfg.SwaggerEnabled || !cfg.CookieSecure {
		t.Fatal("expected staging SwaggerEnabled=false and CookieSecure=true")
	}
	if cfg.NATSURL != "nats://127.0.0.1:28486" || cfg.OTLPTracesEndpoint != "http://127.0.0.1:28487/v1/traces" {
		t.Fatal("expected configured NATS and tracing endpoints")
	}
	if len(cfg.AllowedOrigins) != 2 || cfg.AllowedOrigins[0] != "http://127.0.0.1:28481" || cfg.AllowedOrigins[1] != "https://app.bridgecare.id" {
		t.Fatalf("unexpected trimmed AllowedOrigins: %v", cfg.AllowedOrigins)
	}
	t.Setenv("CORS_ALLOWED_ORIGINS", "*")
	if _, err := LoadService("identity", "28496"); err == nil || !strings.Contains(err.Error(), "CORS_ALLOWED_ORIGINS") {
		t.Fatalf("expected wildcard CORS origin rejection, got %v", err)
	}
}

func TestTURNConfig(t *testing.T) {
	t.Setenv("TURN_URLS", " turn:turn1.bridgecare.local:3478?transport=udp , turns:turn2.bridgecare.local:5349 ")
	t.Setenv("TURN_SECRET", " my-turn-secret ")
	t.Setenv("TURN_TTL_SECONDS", "1800")
	cfg := &Config{}
	loadTURNConfig(cfg)
	if len(cfg.TURNURLs) != 2 || cfg.TURNURLs[0] != "turn:turn1.bridgecare.local:3478?transport=udp" {
		t.Fatalf("unexpected TURNURLs: %v", cfg.TURNURLs)
	}
	if cfg.TURNSecret != "my-turn-secret" || cfg.TURNTTLSeconds != 1800 {
		t.Fatal("unexpected TURN configuration")
	}
	t.Setenv("TURN_TTL_SECONDS", "-5")
	t.Setenv("TURN_URLS", " , , ")
	loadTURNConfig(cfg)
	if cfg.TURNTTLSeconds != 3600 || len(cfg.TURNURLs) != 0 {
		t.Fatal("expected fallback TURNTTLSeconds and no TURN URLs")
	}
}
