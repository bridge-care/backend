package config

import (
	"os"
	"strings"
	"testing"
)

func TestConfigRequiresDatabaseURL(t *testing.T) {
	for _, env := range []string{"development", "test", "production"} {
		cfg := &Config{AppEnv: env}
		if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "DATABASE_URL") {
			t.Errorf("%s: expected DATABASE_URL error, got %v", env, err)
		}
	}
}

func TestConfigLoadDefaults(t *testing.T) {
	for _, key := range []string{
		"APP_ENV",
		"HTTP_HOST",
		"HTTP_PORT",
		"DATABASE_URL",
		"REDIS_URL",
		"SMTP_PORT",
		"CORS_ALLOWED_ORIGINS",
		"JWT_EXPIRY_MINUTES",
		"REFRESH_TOKEN_EXPIRY_DAYS",
		"UPLOADS_DIR",
		"JWT_SIGNING_KEY",
	} {
		t.Setenv(key, "")
	}

	cfg := Load()
	if cfg.HTTPHost != "127.0.0.1" {
		t.Fatalf("expected HTTPHost 127.0.0.1, got %s", cfg.HTTPHost)
	}
	if cfg.HTTPPort != "28480" {
		t.Fatalf("expected HTTPPort 28480, got %s", cfg.HTTPPort)
	}
	if cfg.DatabaseURL != "" {
		t.Fatal("expected no default DATABASE_URL")
	}
	if cfg.RedisURL != "redis://127.0.0.1:28483/0" {
		t.Fatalf("expected RedisURL redis://127.0.0.1:28483/0, got %s", cfg.RedisURL)
	}
	if cfg.SMTPPort != 28485 {
		t.Fatalf("expected SMTPPort 28485, got %d", cfg.SMTPPort)
	}
	if cfg.JWTExpiryMinutes != 15 {
		t.Fatalf("expected JWTExpiryMinutes 15, got %d", cfg.JWTExpiryMinutes)
	}
	if cfg.RefreshTokenExpiryDays != 7 {
		t.Fatalf("expected RefreshTokenExpiryDays 7, got %d", cfg.RefreshTokenExpiryDays)
	}
	if cfg.UploadsDir != "./uploads" {
		t.Fatalf("expected UploadsDir ./uploads, got %s", cfg.UploadsDir)
	}
	if cfg.JWTSigningKey != "" {
		t.Fatal("expected no default JWT_SIGNING_KEY")
	}
	if len(cfg.AllowedOrigins) != 4 || cfg.AllowedOrigins[0] != "http://127.0.0.1:28481" || cfg.AllowedOrigins[2] != "http://127.0.0.1:28488" {
		t.Fatalf("unexpected default AllowedOrigins: %v", cfg.AllowedOrigins)
	}
}

func TestConfigLoadCustomEnv(t *testing.T) {
	t.Setenv("HTTP_HOST", "0.0.0.0")
	t.Setenv("HTTP_PORT", "28490")
	t.Setenv("JWT_EXPIRY_MINUTES", "30")
	t.Setenv("REFRESH_TOKEN_EXPIRY_DAYS", "14")
	t.Setenv("JWT_SIGNING_KEY", "configured-seed")
	t.Setenv("MIDTRANS_IS_PRODUCTION", "true")
	t.Setenv("NATS_URL", " nats://127.0.0.1:28486 ")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "http://127.0.0.1:28487/v1/traces")
	t.Setenv("CORS_ALLOWED_ORIGINS", "https://app.bridgecare.id")
	t.Setenv("UPLOADS_DIR", "/tmp/uploads")

	cfg := Load()
	if cfg.HTTPHost != "0.0.0.0" {
		t.Fatalf("expected HTTPHost 0.0.0.0, got %s", cfg.HTTPHost)
	}
	if cfg.HTTPPort != "28490" {
		t.Fatalf("expected HTTPPort 28490, got %s", cfg.HTTPPort)
	}
	if cfg.JWTExpiryMinutes != 30 {
		t.Fatalf("expected JWTExpiryMinutes 30, got %d", cfg.JWTExpiryMinutes)
	}
	if cfg.RefreshTokenExpiryDays != 14 {
		t.Fatalf("expected RefreshTokenExpiryDays 14, got %d", cfg.RefreshTokenExpiryDays)
	}
	if cfg.JWTSigningKey != "configured-seed" {
		t.Fatalf("expected configured signing key")
	}
	if !cfg.MidtransIsProduction {
		t.Fatalf("expected MidtransIsProduction true")
	}
	if cfg.NATSURL != "nats://127.0.0.1:28486" || cfg.OTLPTracesEndpoint != "http://127.0.0.1:28487/v1/traces" {
		t.Fatal("expected configured NATS and tracing endpoints")
	}
	if cfg.UploadsDir != "/tmp/uploads" {
		t.Fatalf("expected UploadsDir /tmp/uploads, got %s", cfg.UploadsDir)
	}
	if len(cfg.AllowedOrigins) != 1 || cfg.AllowedOrigins[0] != "https://app.bridgecare.id" {
		t.Fatalf("unexpected AllowedOrigins: %v", cfg.AllowedOrigins)
	}
}

func TestApplyDotEnvBytes(t *testing.T) {
	t.Setenv("HTTP_PORT", "28480")
	_ = os.Unsetenv("BRIDGECARE_TEST_DOTENV_KEY")
	_ = os.Unsetenv("BRIDGECARE_TEST_DOTENV_QUOTED")
	defer func() {
		_ = os.Unsetenv("BRIDGECARE_TEST_DOTENV_KEY")
		_ = os.Unsetenv("BRIDGECARE_TEST_DOTENV_QUOTED")
	}()

	raw := strings.Join([]string{
		"# comment line",
		"HTTP_PORT=9999",
		"BRIDGECARE_TEST_DOTENV_KEY=hello_world",
		"BRIDGECARE_TEST_DOTENV_QUOTED=\"quoted value\"",
		"",
	}, "\r\n")

	ApplyDotEnvBytes([]byte(raw))

	if got := os.Getenv("HTTP_PORT"); got != "28480" {
		t.Fatalf("expected existing env HTTP_PORT to take precedence, got %s", got)
	}
	if got := os.Getenv("BRIDGECARE_TEST_DOTENV_KEY"); got != "hello_world" {
		t.Fatalf("expected hello_world, got %s", got)
	}
	if got := os.Getenv("BRIDGECARE_TEST_DOTENV_QUOTED"); got != "quoted value" {
		t.Fatalf("expected quoted value, got %s", got)
	}
}

func TestSwaggerEnabledAndTURNConfig(t *testing.T) {
	t.Setenv("APP_ENV", "production")
	t.Setenv("SWAGGER_ENABLED", "")
	t.Setenv("COOKIE_SECURE", "")
	t.Setenv("CORS_ALLOWED_ORIGINS", " http://127.0.0.1:28481 , https://app.bridgecare.id ")
	t.Setenv("TURN_URLS", " turn:turn1.bridgecare.local:3478?transport=udp , turns:turn2.bridgecare.local:5349 ")
	t.Setenv("TURN_SECRET", " my-turn-secret ")
	t.Setenv("TURN_TTL_SECONDS", "1800")

	cfg := Load()
	if cfg.SwaggerEnabled {
		t.Fatalf("expected SwaggerEnabled false by default in production")
	}
	if !cfg.CookieSecure {
		t.Fatalf("expected CookieSecure true by default in production")
	}
	if len(cfg.AllowedOrigins) != 2 || cfg.AllowedOrigins[0] != "http://127.0.0.1:28481" || cfg.AllowedOrigins[1] != "https://app.bridgecare.id" {
		t.Fatalf("unexpected trimmed AllowedOrigins: %v", cfg.AllowedOrigins)
	}
	if len(cfg.TURNURLs) != 2 || cfg.TURNURLs[0] != "turn:turn1.bridgecare.local:3478?transport=udp" {
		t.Fatalf("unexpected TURNURLs: %v", cfg.TURNURLs)
	}
	if cfg.TURNSecret != "my-turn-secret" || cfg.TURNTTLSeconds != 1800 {
		t.Fatalf("unexpected TURN config secret=%s ttl=%d", cfg.TURNSecret, cfg.TURNTTLSeconds)
	}

	t.Setenv("SWAGGER_ENABLED", "true")
	cfgOverride := Load()
	if !cfgOverride.SwaggerEnabled {
		t.Fatalf("expected SWAGGER_ENABLED=true override in production")
	}

	t.Setenv("APP_ENV", "development")
	t.Setenv("SWAGGER_ENABLED", "false")
	t.Setenv("TURN_TTL_SECONDS", "-5")
	cfgDevDisabled := Load()
	if cfgDevDisabled.SwaggerEnabled {
		t.Fatalf("expected SWAGGER_ENABLED=false override in development")
	}
	if cfgDevDisabled.TURNTTLSeconds != 3600 {
		t.Fatalf("expected fallback TURNTTLSeconds 3600, got %d", cfgDevDisabled.TURNTTLSeconds)
	}

	t.Setenv("SWAGGER_ENABLED", "not-a-bool")
	if !envBoolOrDefault("SWAGGER_ENABLED", true) {
		t.Fatalf("expected fallback true for non-bool SWAGGER_ENABLED")
	}
	if got := splitCommaTrimmed(" , , "); len(got) != 0 {
		t.Fatalf("expected empty slice for blank csv, got %v", got)
	}
}

func TestConfigValidateAndStagingDefaults(t *testing.T) {
	t.Setenv("APP_ENV", "staging")
	t.Setenv("SWAGGER_ENABLED", "")
	t.Setenv("COOKIE_SECURE", "")
	cfgStaging := Load()
	if cfgStaging.SwaggerEnabled || !cfgStaging.CookieSecure {
		t.Fatalf("expected staging SwaggerEnabled=false and CookieSecure=true, got swagger=%v cookie=%v", cfgStaging.SwaggerEnabled, cfgStaging.CookieSecure)
	}

	valid := &Config{
		AppEnv:         "production",
		DatabaseURL:    "postgres://user:pass@127.0.0.1:28482/db",
		AllowedOrigins: []string{"https://app.bridgecare.id"},
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("expected valid production config, got %v", err)
	}

	wildcard := *valid
	wildcard.AllowedOrigins = []string{"*"}
	if err := wildcard.Validate(); err == nil {
		t.Fatalf("expected error when CORS origin contains wildcard")
	}
}
