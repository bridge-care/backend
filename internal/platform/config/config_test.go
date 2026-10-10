package config

import (
	"os"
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
	if len(cfg.AllowedOrigins) == 0 {
		t.Fatalf("expected AllowedOrigins not empty")
	}
}

func TestConfigLoadCustomEnv(t *testing.T) {
	os.Setenv("HTTP_PORT", "9090")
	os.Setenv("JWT_EXPIRY_MINUTES", "30")
	os.Setenv("REFRESH_TOKEN_EXPIRY_DAYS", "14")
	os.Setenv("MIDTRANS_IS_PRODUCTION", "true")
	os.Setenv("CORS_ALLOWED_ORIGINS", "https://app.bridgecare.id")
	defer func() {
		os.Unsetenv("HTTP_PORT")
		os.Unsetenv("JWT_EXPIRY_MINUTES")
		os.Unsetenv("REFRESH_TOKEN_EXPIRY_DAYS")
		os.Unsetenv("MIDTRANS_IS_PRODUCTION")
		os.Unsetenv("CORS_ALLOWED_ORIGINS")
	}()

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
	if !cfg.MidtransIsProduction {
		t.Fatalf("expected MidtransIsProduction true")
	}
	if len(cfg.AllowedOrigins) != 1 || cfg.AllowedOrigins[0] != "https://app.bridgecare.id" {
		t.Fatalf("unexpected AllowedOrigins: %v", cfg.AllowedOrigins)
	}
}
