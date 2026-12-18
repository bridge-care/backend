package config

import (
	"os"
	"strconv"
	"strings"
)

type Config struct {
	AppEnv                  string
	HTTPPort                string
	SwaggerEnabled          bool
	DatabaseURL             string
	RedisURL                string
	JWTSecret               string
	JWTRefreshSecret        string
	JWTExpiryMinutes        int
	RefreshTokenExpiryDays  int
	MidtransServerKey       string
	MidtransClientKey       string
	MidtransIsProduction    bool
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
}

func Load() *Config {
	loadDotEnv()

	cfg := &Config{}
	loadCoreAndNetwork(cfg)
	loadAuthConfig(cfg)
	loadExternalConfig(cfg)
	return cfg
}

func loadCoreAndNetwork(cfg *Config) {
	cfg.AppEnv = envOrDefault("APP_ENV", "development")
	cfg.HTTPPort = envOrDefault("HTTP_PORT", "8080")
	cfg.SwaggerEnabled = envBoolOrDefault("SWAGGER_ENABLED", cfg.AppEnv != "production")
	cfg.DatabaseURL = envOrDefault("DATABASE_URL", "postgres://postgres:postgres@localhost:5432/bridgecare_db?sslmode=disable")
	cfg.RedisURL = envOrDefault("REDIS_URL", "redis://localhost:6379/0")
	cfg.UploadsDir = envOrDefault("UPLOADS_DIR", "./uploads")

	originsStr := os.Getenv("CORS_ALLOWED_ORIGINS")
	if originsStr != "" {
		cfg.AllowedOrigins = splitCommaTrimmed(originsStr)
	}
	if len(cfg.AllowedOrigins) == 0 {
		cfg.AllowedOrigins = []string{"http://localhost:5173", "http://localhost"}
	}
}

func loadAuthConfig(cfg *Config) {
	cfg.JWTSecret = envOrDefault("JWT_SECRET", "bridgecare-super-secret-jwt-key-2026")
	cfg.JWTRefreshSecret = envOrDefault("JWT_REFRESH_SECRET", "bridgecare-super-secret-refresh-key-2026")
	cfg.JWTExpiryMinutes = envIntOrDefault("JWT_EXPIRY_MINUTES", 15)
	cfg.RefreshTokenExpiryDays = envIntOrDefault("REFRESH_TOKEN_EXPIRY_DAYS", 7)
}

func loadExternalConfig(cfg *Config) {
	cfg.MidtransServerKey = os.Getenv("MIDTRANS_SERVER_KEY")
	cfg.MidtransClientKey = os.Getenv("MIDTRANS_CLIENT_KEY")
	cfg.MidtransIsProduction = os.Getenv("MIDTRANS_IS_PRODUCTION") == "true"
	cfg.TURNURLs = splitCommaTrimmed(os.Getenv("TURN_URLS"))
	cfg.TURNSecret = strings.TrimSpace(os.Getenv("TURN_SECRET"))
	cfg.TURNTTLSeconds = envIntOrDefault("TURN_TTL_SECONDS", 3600)
	if cfg.TURNTTLSeconds <= 0 {
		cfg.TURNTTLSeconds = 3600
	}
	cfg.FirebaseCredentialsFile = os.Getenv("FIREBASE_CREDENTIALS_FILE")
	cfg.SMTPHost = os.Getenv("SMTP_HOST")
	cfg.SMTPPort = envIntOrDefault("SMTP_PORT", 587)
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
