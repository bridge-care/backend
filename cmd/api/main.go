package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
	"github.com/jackc/pgx/v5/pgxpool"
	goredis "github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"
	httpSwagger "github.com/swaggo/http-swagger/v2"

	"github.com/bridge-care/backend/internal/domain/admin"
	"github.com/bridge-care/backend/internal/domain/ambulance"
	"github.com/bridge-care/backend/internal/domain/auth"
	"github.com/bridge-care/backend/internal/domain/booking"
	"github.com/bridge-care/backend/internal/domain/consultation"
	"github.com/bridge-care/backend/internal/domain/payment"
	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/platform/logger"
	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/platform/notification"
	"github.com/bridge-care/backend/internal/platform/realtime"
	"github.com/bridge-care/backend/internal/platform/redis"
	"github.com/bridge-care/backend/internal/platform/response"
	"github.com/bridge-care/backend/internal/platform/storage"
)

const appVersion = "0.1.0"

type domainHandlers struct {
	auth         *auth.Handler
	authChecker  middleware.TokenRevocationChecker
	booking      *booking.Handler
	consultation *consultation.Handler
	ambulance    *ambulance.Handler
	payment      *payment.Handler
	storage      *storage.Handler
	admin        *admin.Handler
}

func main() {
	decimal.MarshalJSONWithoutQuotes = true
	cfg := config.Load()
	logger.Setup(cfg.AppEnv)
	if err := cfg.Validate(); err != nil {
		logger.Error("invalid application configuration", "error", err.Error())
		os.Exit(1)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pgPool, redisClient := initDependencies(ctx, cfg)
	defer pgPool.Close()
	defer func() {
		if err := redisClient.Close(); err != nil {
			logger.Warn("redis close error", "error", err.Error())
		}
	}()

	handlers := wireDomains(ctx, cfg, pgPool, redisClient)
	router := buildRouter(cfg, pgPool, redisClient, handlers)
	serveWithGracefulShutdown(cfg.HTTPHost, cfg.HTTPPort, router)
}

func initDependencies(ctx context.Context, cfg *config.Config) (*pgxpool.Pool, *goredis.Client) {
	pgPool, err := database.NewPostgresPool(ctx, cfg.DatabaseURL)
	if err != nil {
		logger.Error("postgres initialization failed", "error", err.Error())
		os.Exit(1)
	}
	logger.Info("postgres connection pool initialized successfully")

	if migErr := database.RunMigrations(ctx, pgPool, "migrations"); migErr != nil {
		pgPool.Close()
		logger.Error("database migrations failed", "error", migErr.Error())
		os.Exit(1)
	}
	logger.Info("database migrations applied successfully")

	redisClient, err := redis.NewRedisClient(ctx, cfg.RedisURL)
	if err != nil {
		pgPool.Close()
		logger.Error("redis initialization failed", "error", err.Error())
		os.Exit(1)
	}
	logger.Info("redis client initialized successfully")
	return pgPool, redisClient
}

func wireDomains(ctx context.Context, cfg *config.Config, pgPool *pgxpool.Pool, redisClient *goredis.Client) *domainHandlers {
	auditService := audit.NewAuditService(pgPool)
	_ = notification.NewNotificationService(ctx, notification.Config{
		FirebaseCredentialsFile: cfg.FirebaseCredentialsFile,
		SMTPHost:                cfg.SMTPHost,
		SMTPPort:                cfg.SMTPPort,
		SMTPUser:                cfg.SMTPUser,
		SMTPPassword:            cfg.SMTPPassword,
		SMTPFromEmail:           cfg.SMTPFromEmail,
		SMTPFromName:            cfg.SMTPFromName,
	}, pgPool)

	fileStorage := storage.NewFileStorage(cfg.UploadsDir, "/api/v1/uploads", 5*1024*1024)
	storageRepo := storage.NewRepository(pgPool)
	authService := auth.NewService(auth.NewRepository(pgPool), cfg, redisClient)
	authService.SetAuditLogger(auditService)
	authService.SetFileOwnershipChecker(storageRepo)
	paymentService := payment.NewService(payment.NewRepository(pgPool), cfg, redisClient)
	paymentService.SetAuditLogger(auditService)
	bookingService := booking.NewService(booking.NewRepository(pgPool), redisClient, paymentService)
	bookingService.SetAuditLogger(auditService)
	broker := realtime.NewBroker(redisClient)
	consultationService := consultation.NewService(consultation.NewRepository(pgPool), redisClient, paymentService, broker, cfg)
	consultationService.SetAuditLogger(auditService)
	consultationService.SetFileOwnershipChecker(storageRepo)
	wsHub := consultation.NewHub(consultationService, broker, cfg.AllowedOrigins)
	go wsHub.Run()
	ambulanceService := ambulance.NewService(ambulance.NewRepository(pgPool), redisClient, paymentService, broker, cfg)
	ambulanceService.SetAuditLogger(auditService)
	ambHub := ambulance.NewHub(ambulanceService, broker, cfg.AllowedOrigins)
	go ambHub.Run()
	adminService := admin.NewService(admin.NewRepository(pgPool), auditService)
	adminService.SetTokenRevoker(authService, time.Duration(cfg.RefreshTokenExpiryDays)*24*time.Hour)

	return &domainHandlers{
		auth:         auth.NewHandler(authService, cfg.CookieSecure, cfg.RefreshTokenExpiryDays),
		authChecker:  authService,
		booking:      booking.NewHandler(bookingService),
		consultation: consultation.NewHandler(consultationService, wsHub),
		ambulance:    ambulance.NewHandler(ambulanceService, ambHub),
		payment:      payment.NewHandler(paymentService),
		storage:      storage.NewHandler(fileStorage, storageRepo),
		admin:        admin.NewHandler(adminService),
	}
}

func buildRouter(cfg *config.Config, pgPool *pgxpool.Pool, redisClient *goredis.Client, h *domainHandlers) *chi.Mux {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(middleware.SecurityHeaders(cfg.CookieSecure))
	r.Use(middleware.MaxJSONBody(1 << 20))
	r.Use(middleware.Logger)
	r.Use(chimiddleware.Recoverer)
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins:   cfg.AllowedOrigins,
		AllowedMethods:   []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type", "X-CSRF-Token", "X-Request-ID", "Idempotency-Key", "traceparent"},
		ExposedHeaders:   []string{"Link", "Set-Cookie", "X-Request-ID", "Retry-After"},
		AllowCredentials: true,
		MaxAge:           300,
	}))
	r.Use(scopedRateLimit(redisClient))

	r.Get("/api/v1/health", newHealthHandler(
		func(ctx context.Context) error {
			if pgPool == nil {
				return errors.New("postgres pool is nil")
			}
			return pgPool.Ping(ctx)
		},
		func(ctx context.Context) error {
			if redisClient == nil {
				return errors.New("redis client is nil")
			}
			return redisClient.Ping(ctx).Err()
		},
	))
	registerSwaggerRoutes(r, cfg.SwaggerEnabled)

	if h == nil {
		return r
	}

	baseAuthMW := middleware.Authenticate(cfg.JWTSecret, h.authChecker)
	authMiddleware := withAuthAndIdempotency(baseAuthMW, middleware.Idempotency(redisClient, 24*time.Hour))
	if h.auth != nil {
		h.auth.RegisterRoutes(r, baseAuthMW)
	}
	if h.booking != nil {
		h.booking.RegisterRoutes(r, authMiddleware)
	}
	if h.consultation != nil {
		h.consultation.RegisterRoutes(r, authMiddleware)
	}
	if h.ambulance != nil {
		h.ambulance.RegisterRoutes(r, authMiddleware)
	}
	if h.payment != nil {
		h.payment.RegisterRoutes(r, baseAuthMW)
	}
	if h.storage != nil {
		h.storage.RegisterRoutes(r, baseAuthMW)
	}

	if h.admin != nil {
		h.admin.RegisterRoutes(r, authMiddleware)
	}
	return r
}

func scopedRateLimit(redisClient *goredis.Client) func(http.Handler) http.Handler {
	loginRL := middleware.RateLimit(redisClient, middleware.RateLimitConfig{Name: "auth-login", Limit: 20, Window: time.Minute, ByMail: true})
	registerRL := middleware.RateLimit(redisClient, middleware.RateLimitConfig{Name: "auth-register", Limit: 10, Window: time.Minute})
	refreshRL := middleware.RateLimit(redisClient, middleware.RateLimitConfig{Name: "auth-refresh", Limit: 30, Window: time.Minute})
	uploadRL := middleware.RateLimit(redisClient, middleware.RateLimitConfig{Name: "upload", Limit: 20, Window: time.Minute})
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				switch r.URL.Path {
				case "/api/v1/auth/login":
					loginRL(next).ServeHTTP(w, r)
					return
				case "/api/v1/auth/register/patient", "/api/v1/auth/register/provider":
					registerRL(next).ServeHTTP(w, r)
					return
				case "/api/v1/auth/refresh":
					refreshRL(next).ServeHTTP(w, r)
					return
				case "/api/v1/uploads/documents":
					uploadRL(next).ServeHTTP(w, r)
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

func withAuthAndIdempotency(authMW, idemMW func(http.Handler) http.Handler) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return authMW(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost && isIdempotentEndpoint(r.URL.Path) {
				idemMW(next).ServeHTTP(w, r)
				return
			}
			next.ServeHTTP(w, r)
		}))
	}
}

func isIdempotentEndpoint(path string) bool {
	switch path {
	case "/api/v1/bookings", "/api/v1/consultations", "/api/v1/ambulance/requests", "/api/v1/admin/refunds":
		return true
	default:
		return false
	}
}

func newHealthHandler(pgCheck func(context.Context) error, redisCheck func(context.Context) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		pgStatus := "up"
		if pgCheck == nil || pgCheck(r.Context()) != nil {
			pgStatus = "down"
		}
		redisStatus := "up"
		if redisCheck == nil || redisCheck(r.Context()) != nil {
			redisStatus = "down"
		}
		status := map[string]string{
			"postgres": pgStatus,
			"redis":    redisStatus,
			"version":  appVersion,
		}
		if pgStatus != "up" || redisStatus != "up" {
			response.Error(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "One or more core dependencies are unavailable", status)
			return
		}
		response.Success(w, http.StatusOK, "Bridge Care API is healthy", status)
	}
}

func registerSwaggerRoutes(r *chi.Mux, enabled bool) {
	if !enabled {
		return
	}
	r.Get("/swagger/openapi.yaml", func(w http.ResponseWriter, r *http.Request) {
		specPath := resolveOpenAPIPath()
		if specPath == "" {
			response.Error(w, http.StatusNotFound, "OPENAPI_SPEC_NOT_FOUND", "OpenAPI specification file not found", nil)
			return
		}
		w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
		http.ServeFile(w, r, specPath)
	})
	r.Get("/swagger", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/swagger/index.html", http.StatusMovedPermanently)
	})
	r.Get("/swagger/*", httpSwagger.Handler(httpSwagger.URL("/swagger/openapi.yaml")))
}

func resolveOpenAPIPath() string {
	candidates := []string{
		"docs/openapi/openapi.yaml",
		"../../docs/openapi/openapi.yaml",
	}
	for _, path := range candidates {
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}
	return ""
}

func serveWithGracefulShutdown(host, port string, handler http.Handler) {
	addr := net.JoinHostPort(host, port)
	server := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	stopChan := make(chan os.Signal, 1)
	signal.Notify(stopChan, os.Interrupt, syscall.SIGTERM)

	go func() {
		logger.Info("bridge care HTTP server listening", "addr", addr)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Error("listen and serve error", "error", err.Error())
		}
	}()

	<-stopChan
	logger.Info("shutting down bridge care HTTP server...")

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()

	if err := server.Shutdown(shutdownCtx); err != nil {
		logger.Error("server forced to shutdown", "error", err.Error())
	}
	logger.Info("bridge care HTTP server exited gracefully")
}
