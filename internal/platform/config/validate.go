package config

import (
	"errors"
	"net"
	"strings"
)

func (c *Config) IsDevOrTest() bool {
	env := strings.ToLower(strings.TrimSpace(c.AppEnv))
	return env == "development" || env == "test"
}

func (c *Config) validateAllowedOrigins() error {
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

func validatePaymentAddress(address string) error {
	host, port, err := net.SplitHostPort(address)
	if err != nil || host == "" || !validPaymentPort(port) || strings.ContainsAny(host, "@/?# \t\r\n") {
		return errors.New("PAYMENT_GRPC_ADDR must be a host and port")
	}
	return nil
}
