package config

import (
	"errors"
	"strings"
)

func (c *Config) IsDevOrTest() bool {
	env := strings.ToLower(strings.TrimSpace(c.AppEnv))
	return env == "development" || env == "test"
}

func (c *Config) Validate() error {
	if c == nil {
		return errors.New("config cannot be nil")
	}
	if strings.TrimSpace(c.DatabaseURL) == "" {
		return errors.New("DATABASE_URL must be configured")
	}
	if c.IsDevOrTest() {
		return nil
	}
	for _, origin := range c.AllowedOrigins {
		if strings.Contains(strings.TrimSpace(origin), "*") {
			return errors.New("CORS_ALLOWED_ORIGINS cannot contain wildcard '*' in non-development environments")
		}
	}
	return nil
}
