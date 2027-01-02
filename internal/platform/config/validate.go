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

func (c *Config) Validate() error {
	if c == nil {
		return errors.New("config cannot be nil")
	}
	if c.trustedProxiesErr != nil {
		return c.trustedProxiesErr
	}
	if strings.TrimSpace(c.DatabaseURL) == "" {
		return errors.New("DATABASE_URL must be configured")
	}
	if c.PaymentGRPCAddr != "" {
		if err := validatePaymentAddress(c.PaymentGRPCAddr); err != nil {
			return err
		}
		if c.NATSURL == "" {
			return errors.New("NATS_URL must be configured with PAYMENT_GRPC_ADDR")
		}
		if err := c.PaymentTokens.validate(false); err != nil {
			return err
		}
	}
	return c.validateAllowedOrigins()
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
