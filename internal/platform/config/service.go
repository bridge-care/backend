package config

import (
	"errors"
	"net/mail"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
)

func LoadService(name, defaultPort string) (*Config, error) {
	trustedProxies, err := loadTrustedProxies()
	if err != nil {
		return nil, err
	}
	cfg := &Config{
		TrustedProxies:     trustedProxies,
		AppEnv:             envOrDefault("APP_ENV", "development"),
		HTTPHost:           envOrDefault("HTTP_HOST", "127.0.0.1"),
		HTTPPort:           envOrDefault("HTTP_PORT", defaultPort),
		DatabaseURL:        strings.TrimSpace(os.Getenv("DATABASE_URL")),
		NATSURL:            strings.TrimSpace(os.Getenv("NATS_URL")),
		OTLPTracesEndpoint: strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT")),
	}
	if cfg.DatabaseURL == "" {
		return nil, errors.New("DATABASE_URL must be configured")
	}
	if cfg.NATSURL == "" {
		return nil, errors.New("NATS_URL must be configured")
	}
	switch name {
	case "identity":
		cfg.SwaggerEnabled = swaggerEnabled(cfg.AppEnv)
		cfg.RedisURL = strings.TrimSpace(os.Getenv("REDIS_URL"))
		if cfg.RedisURL == "" {
			if !cfg.IsDevOrTest() {
				return nil, errors.New("REDIS_URL must be configured")
			}
			cfg.RedisURL = "redis://127.0.0.1:28483/0"
		}
		cfg.CookieSecure = envBoolOrDefault("COOKIE_SECURE", !cfg.IsDevOrTest())
		cfg.UploadsDir = envOrDefault("UPLOADS_DIR", "./uploads")
		loadAllowedOrigins(cfg)
		loadAuthConfig(cfg)
		if err := cfg.validateAllowedOrigins(); err != nil {
			return nil, err
		}
	case "notification":
		loadNotificationConfig(cfg)
		if err := validateServiceSMTP(cfg); err != nil {
			return nil, err
		}
	case "reporting", "payment":
		if err := loadReportingConfig(cfg); err != nil {
			return nil, err
		}
		if name == "payment" {
			if err := loadPaymentServiceConfig(cfg); err != nil {
				return nil, err
			}
		}
	case "ambulance":
		if err := loadAmbulanceServiceConfig(cfg); err != nil {
			return nil, err
		}
	case "booking":
		if err := loadOrderServiceConfig(cfg, "PAYMENT_BOOKING_TOKEN", &cfg.PaymentTokens.Booking); err != nil {
			return nil, err
		}
	case "consultation":
		if err := loadConsultationServiceConfig(cfg); err != nil {
			return nil, err
		}
	default:
		return nil, errors.New("unknown service")
	}
	return cfg, nil
}

func loadReportingConfig(cfg *Config) error {
	cfg.RedisURL = strings.TrimSpace(os.Getenv("REDIS_URL"))
	cfg.IdentityJWKSURL = strings.TrimSpace(os.Getenv("IDENTITY_JWKS_URL"))
	if cfg.IsDevOrTest() {
		if cfg.RedisURL == "" {
			cfg.RedisURL = "redis://127.0.0.1:28483/0"
		}
		if cfg.IdentityJWKSURL == "" {
			cfg.IdentityJWKSURL = "http://127.0.0.1:28496/.well-known/jwks.json"
		}
	}
	if cfg.RedisURL == "" {
		return errors.New("REDIS_URL must be configured")
	}
	endpoint, err := url.Parse(cfg.IdentityJWKSURL)
	if err != nil || endpoint.Hostname() == "" || (endpoint.Scheme != "http" && endpoint.Scheme != "https") || endpoint.User != nil {
		return errors.New("IDENTITY_JWKS_URL must be a valid HTTP or HTTPS URL without credentials")
	}
	return nil
}

func validateServiceSMTP(cfg *Config) error {
	if strings.ContainsAny(cfg.SMTPFromName, "\r\n") {
		return errors.New("SMTP_FROM_NAME must not contain CR or LF")
	}
	if strings.ContainsAny(cfg.SMTPFromEmail, "\r\n") {
		return errors.New("SMTP_FROM_EMAIL must not contain CR or LF")
	}
	cfg.SMTPHost = strings.TrimSpace(cfg.SMTPHost)
	if cfg.SMTPHost == "" {
		return nil
	}
	_, ipErr := netip.ParseAddr(cfg.SMTPHost)
	if strings.ContainsAny(cfg.SMTPHost, "/[]@?# \t\r\n") || (strings.Contains(cfg.SMTPHost, ":") && ipErr != nil) {
		return errors.New("SMTP_HOST must be a hostname or IP address without a scheme or port")
	}
	port, err := strconv.Atoi(strings.TrimSpace(os.Getenv("SMTP_PORT")))
	if err != nil || port < 1 || port > 65535 {
		return errors.New("SMTP_PORT must be an integer between 1 and 65535 when SMTP_HOST is set")
	}
	cfg.SMTPPort = port
	from := strings.TrimSpace(cfg.SMTPFromEmail)
	address, err := mail.ParseAddress(from)
	if err != nil || address.Address != from {
		return errors.New("SMTP_FROM_EMAIL must be a valid email address when SMTP_HOST is set")
	}
	if cfg.SMTPUser != "" && cfg.SMTPPassword == "" {
		return errors.New("SMTP_PASSWORD must be configured with SMTP_USER")
	}
	if cfg.SMTPUser == "" && cfg.SMTPPassword != "" {
		return errors.New("SMTP_USER must be configured with SMTP_PASSWORD")
	}
	return nil
}
