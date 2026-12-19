package config

import (
	"errors"
	"fmt"
	"strings"
)

const (
	defaultDevJWTSecret        = "bridgecare-super-secret-jwt-key-2026"
	defaultDevJWTRefreshSecret = "bridgecare-super-secret-refresh-key-2026"
	minSecretByteLength        = 32
)

var insecurePlaceholderSecrets = map[string]struct{}{
	defaultDevJWTSecret:        {},
	defaultDevJWTRefreshSecret: {},
	"changeme":                 {},
	"secret":                   {},
	"your-secret":              {},
	"default":                  {},
}

func (c *Config) IsDevOrTest() bool {
	env := strings.ToLower(strings.TrimSpace(c.AppEnv))
	return env == "development" || env == "test"
}

func (c *Config) Validate() error {
	if c == nil {
		return errors.New("config cannot be nil")
	}
	if c.IsDevOrTest() {
		return nil
	}
	if strings.TrimSpace(c.DatabaseURL) == "" {
		return errors.New("DATABASE_URL must be configured in non-development environments")
	}
	if err := validateStrongSecret("JWT_SECRET", c.JWTSecret); err != nil {
		return err
	}
	if err := validateStrongSecret("JWT_REFRESH_SECRET", c.JWTRefreshSecret); err != nil {
		return err
	}
	if c.JWTSecret == c.JWTRefreshSecret {
		return errors.New("JWT_SECRET and JWT_REFRESH_SECRET must be distinct")
	}
	for _, origin := range c.AllowedOrigins {
		if strings.Contains(strings.TrimSpace(origin), "*") {
			return errors.New("CORS_ALLOWED_ORIGINS cannot contain wildcard '*' in non-development environments")
		}
	}
	return nil
}

func validateStrongSecret(name, value string) error {
	trimmed := strings.TrimSpace(value)
	if len(trimmed) < minSecretByteLength {
		return fmt.Errorf("%s must be at least %d bytes in non-development environments", name, minSecretByteLength)
	}
	if _, forbidden := insecurePlaceholderSecrets[strings.ToLower(trimmed)]; forbidden {
		return fmt.Errorf("%s cannot use a default or placeholder value in non-development environments", name)
	}
	return nil
}
