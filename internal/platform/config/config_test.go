package config

import (
	"os"
	"strings"
	"testing"
)

func TestConfigLoadDefaults(t *testing.T) {
	cfg := Load()
	if cfg.HTTPPort != "8080" {
		t.Fatalf("expected HTTPPort 8080, got %s", cfg.HTTPPort)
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
	if cfg.JWTRefreshSecret == "" {
		t.Fatalf("expected non-empty JWTRefreshSecret")
	}
	if len(cfg.AllowedOrigins) == 0 {
		t.Fatalf("expected AllowedOrigins not empty")
	}
}

func TestConfigLoadCustomEnv(t *testing.T) {
	t.Setenv("HTTP_PORT", "9090")
	t.Setenv("JWT_EXPIRY_MINUTES", "30")
	t.Setenv("REFRESH_TOKEN_EXPIRY_DAYS", "14")
	t.Setenv("JWT_REFRESH_SECRET", "custom-refresh-secret")
	t.Setenv("MIDTRANS_IS_PRODUCTION", "true")
	t.Setenv("CORS_ALLOWED_ORIGINS", "https://app.bridgecare.id")
	t.Setenv("UPLOADS_DIR", "/tmp/uploads")

	cfg := Load()
	if cfg.HTTPPort != "9090" {
		t.Fatalf("expected HTTPPort 9090, got %s", cfg.HTTPPort)
	}
	if cfg.JWTExpiryMinutes != 30 {
		t.Fatalf("expected JWTExpiryMinutes 30, got %d", cfg.JWTExpiryMinutes)
	}
	if cfg.RefreshTokenExpiryDays != 14 {
		t.Fatalf("expected RefreshTokenExpiryDays 14, got %d", cfg.RefreshTokenExpiryDays)
	}
	if cfg.JWTRefreshSecret != "custom-refresh-secret" {
		t.Fatalf("expected custom refresh secret, got %s", cfg.JWTRefreshSecret)
	}
	if !cfg.MidtransIsProduction {
		t.Fatalf("expected MidtransIsProduction true")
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
