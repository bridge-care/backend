package config

import (
	"os"
	"strconv"
	"strings"
)

type Config struct {
	HTTPPort               string
	DatabaseURL            string
	RedisURL               string
	JWTSecret              string
	JWTExpiryMinutes       int
	RefreshTokenExpiryDays int
	MidtransServerKey      string
	MidtransClientKey      string
	MidtransIsProduction   bool
	AllowedOrigins         []string
}

func Load() *Config {
	port := os.Getenv("HTTP_PORT")
	if port == "" {
		port = "8080"
	}

	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		dbURL = "postgres://postgres:postgres@localhost:5432/bridgecare_db?sslmode=disable"
	}

	redisURL := os.Getenv("REDIS_URL")
	if redisURL == "" {
		redisURL = "redis://localhost:6379/0"
	}

	jwtSecret := os.Getenv("JWT_SECRET")
	if jwtSecret == "" {
		jwtSecret = "bridgecare-super-secret-jwt-key-2026"
	}

	jwtMinutes := 15
	if val := os.Getenv("JWT_EXPIRY_MINUTES"); val != "" {
		if parsed, err := strconv.Atoi(val); err == nil {
			jwtMinutes = parsed
		}
	}

	refreshDays := 7
	if val := os.Getenv("REFRESH_TOKEN_EXPIRY_DAYS"); val != "" {
		if parsed, err := strconv.Atoi(val); err == nil {
			refreshDays = parsed
		}
	}

	originsStr := os.Getenv("CORS_ALLOWED_ORIGINS")
	var origins []string
	if originsStr != "" {
		origins = strings.Split(originsStr, ",")
	} else {
		origins = []string{"http://localhost:5173", "http://localhost"}
	}

	isProd := false
	if val := os.Getenv("MIDTRANS_IS_PRODUCTION"); val == "true" {
		isProd = true
	}

	return &Config{
		HTTPPort:               port,
		DatabaseURL:            dbURL,
		RedisURL:               redisURL,
		JWTSecret:              jwtSecret,
		JWTExpiryMinutes:       jwtMinutes,
		RefreshTokenExpiryDays: refreshDays,
		MidtransServerKey:      os.Getenv("MIDTRANS_SERVER_KEY"),
		MidtransClientKey:      os.Getenv("MIDTRANS_CLIENT_KEY"),
		MidtransIsProduction:   isProd,
		AllowedOrigins:         origins,
	}
}
