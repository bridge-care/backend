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
	MidtransClientKey       string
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
	trustedProxiesErr       error
}

func Load() *Config {
	loadDotEnv()

	cfg := &Config{}
	cfg.TrustedProxies, cfg.trustedProxiesErr = loadTrustedProxies()
	loadCoreAndNetwork(cfg)
	loadAuthConfig(cfg)
	loadExternalConfig(cfg)
	cfg.PaymentGRPCAddr = strings.TrimSpace(os.Getenv("PAYMENT_GRPC_ADDR"))
	if cfg.PaymentGRPCAddr != "" {
		cfg.PaymentTokens = readPaymentTokens()
	}
	return cfg
}

func loadTrustedProxies() ([]netip.Prefix, error) {
	prefixes, err := clientip.Parse(os.Getenv("TRUSTED_PROXIES"))
	if err != nil {
		return nil, fmt.Errorf("TRUSTED_PROXIES: %w", err)
	}
	return prefixes, nil
}

func loadCoreAndNetwork(cfg *Config) {
	cfg.AppEnv = envOrDefault("APP_ENV", "development")
	envLower := strings.ToLower(strings.TrimSpace(cfg.AppEnv))
	cfg.HTTPHost = envOrDefault("HTTP_HOST", "127.0.0.1")
	cfg.HTTPPort = envOrDefault("HTTP_PORT", "28480")
	cfg.SwaggerEnabled = swaggerEnabled(cfg.AppEnv)
	cfg.CookieSecure = envBoolOrDefault("COOKIE_SECURE", envLower != "development" && envLower != "test")
	cfg.DatabaseURL = os.Getenv("DATABASE_URL")
	cfg.RedisURL = envOrDefault("REDIS_URL", "redis://127.0.0.1:28483/0")
	cfg.NATSURL = strings.TrimSpace(os.Getenv("NATS_URL"))
	cfg.OTLPTracesEndpoint = strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT"))
	cfg.UploadsDir = envOrDefault("UPLOADS_DIR", "./uploads")
	loadAllowedOrigins(cfg)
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

func loadExternalConfig(cfg *Config) {
	cfg.MidtransServerKey = os.Getenv("MIDTRANS_SERVER_KEY")
	cfg.MidtransClientKey = os.Getenv("MIDTRANS_CLIENT_KEY")
	cfg.MidtransIsProduction = os.Getenv("MIDTRANS_IS_PRODUCTION") == "true"
	loadTURNConfig(cfg)
	loadNotificationConfig(cfg)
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
