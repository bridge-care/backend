package config

import (
	"fmt"
	"net/netip"
	"os"
	"strconv"
	"strings"

	"github.com/bridge-care/backend/internal/platform/clientip"
)

type Config struct {
	AppEnv                  string
	HTTPHost                string
	HTTPPort                string
	SwaggerEnabled          bool
	CookieSecure            bool
	DatabaseURL             string
	RedisURL                string
	NATSURL                 string
	OTLPTracesEndpoint      string
	IdentityJWKSURL         string
	JWTSigningKey           string
	JWTExpiryMinutes        int
	RefreshTokenExpiryDays  int
	MidtransServerKey       string
	MidtransIsProduction    bool
	PaymentGRPCAddr         string
	PaymentTokens           PaymentTokens
	AllowedOrigins          []string
	TURNURLs                []string
	TURNSecret              string
	TURNTTLSeconds          int
	FirebaseCredentialsFile string
	SMTPHost                string
	SMTPPort                int
	SMTPUser                string
	SMTPPassword            string
	SMTPFromEmail           string
	SMTPFromName            string
	UploadsDir              string
	TrustedProxies          []netip.Prefix
}

func loadTrustedProxies() ([]netip.Prefix, error) {
	prefixes, err := clientip.Parse(os.Getenv("TRUSTED_PROXIES"))
	if err != nil {
		return nil, fmt.Errorf("TRUSTED_PROXIES: %w", err)
	}
	return prefixes, nil
}

func swaggerEnabled(appEnv string) bool {
	return envBoolOrDefault("SWAGGER_ENABLED", strings.ToLower(strings.TrimSpace(appEnv)) == "development")
}

func loadAllowedOrigins(cfg *Config) {
	originsStr := os.Getenv("CORS_ALLOWED_ORIGINS")
	if originsStr != "" {
		cfg.AllowedOrigins = splitCommaTrimmed(originsStr)
	}
	if len(cfg.AllowedOrigins) == 0 {
		cfg.AllowedOrigins = []string{
			"http://127.0.0.1:28481",
			"http://localhost:28481",
			"http://127.0.0.1:28488",
			"http://localhost:28488",
		}
	}
}

func loadAuthConfig(cfg *Config) {
	cfg.JWTSigningKey = os.Getenv("JWT_SIGNING_KEY")
	cfg.JWTExpiryMinutes = envIntOrDefault("JWT_EXPIRY_MINUTES", 15)
	cfg.RefreshTokenExpiryDays = envIntOrDefault("REFRESH_TOKEN_EXPIRY_DAYS", 7)
}

func loadTURNConfig(cfg *Config) {
	cfg.TURNURLs = splitCommaTrimmed(os.Getenv("TURN_URLS"))
	cfg.TURNSecret = strings.TrimSpace(os.Getenv("TURN_SECRET"))
	cfg.TURNTTLSeconds = envIntOrDefault("TURN_TTL_SECONDS", 3600)
	if cfg.TURNTTLSeconds <= 0 {
		cfg.TURNTTLSeconds = 3600
	}
}

func loadNotificationConfig(cfg *Config) {
	cfg.FirebaseCredentialsFile = os.Getenv("FIREBASE_CREDENTIALS_FILE")
	cfg.SMTPHost = os.Getenv("SMTP_HOST")
	cfg.SMTPPort = envIntOrDefault("SMTP_PORT", 28485)
	cfg.SMTPUser = os.Getenv("SMTP_USER")
	cfg.SMTPPassword = os.Getenv("SMTP_PASSWORD")
	cfg.SMTPFromEmail = os.Getenv("SMTP_FROM_EMAIL")
	cfg.SMTPFromName = envOrDefault("SMTP_FROM_NAME", "Bridge Care Platform")
}

func splitCommaTrimmed(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func envBoolOrDefault(key string, fallback bool) bool {
	val := strings.TrimSpace(os.Getenv(key))
	if val == "" {
		return fallback
	}
	parsed, err := strconv.ParseBool(val)
	if err != nil {
		return fallback
	}
	return parsed
}

func envOrDefault(key, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return fallback
}

func envIntOrDefault(key string, fallback int) int {
	if val := os.Getenv(key); val != "" {
		if parsed, err := strconv.Atoi(val); err == nil {
			return parsed
		}
	}
	return fallback
}
