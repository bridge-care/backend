package main

import (
	"context"
	"crypto/ed25519"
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

	"github.com/bridge-care/backend/internal/domain/ambulance"
	"github.com/bridge-care/backend/internal/domain/auth"
	"github.com/bridge-care/backend/internal/domain/booking"
	"github.com/bridge-care/backend/internal/domain/consultation"
	notificationdomain "github.com/bridge-care/backend/internal/domain/notification"
	"github.com/bridge-care/backend/internal/domain/payment"
	"github.com/bridge-care/backend/internal/domain/reporting"
	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/platform/events"
	"github.com/bridge-care/backend/internal/platform/identitycopy"
	"github.com/bridge-care/backend/internal/platform/logger"
	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/platform/notification"
	"github.com/bridge-care/backend/internal/platform/realtime"
	"github.com/bridge-care/backend/internal/platform/redis"
	"github.com/bridge-care/backend/internal/platform/response"
	"github.com/bridge-care/backend/internal/platform/storage"
	"github.com/bridge-care/backend/internal/platform/token"
	"github.com/bridge-care/backend/internal/platform/tracing"
)

const appVersion = "0.1.0"

type domainHandlers struct {
	auth          *auth.Handler
	authChecker   middleware.TokenRevocationChecker
	publicKey     ed25519.PublicKey
	booking       *booking.Handler
	consultation  *consultation.Handler
	ambulance     *ambulance.Handler
	payment       *payment.Handler
	storage       *storage.Handler
	reporting     *reporting.Handler
	notifier      *notificationdomain.Worker
	billing       *ambulance.Service
	subscriptions []events.Subscription
}

func main() {
	if err := run(); err != nil {
		os.Exit(1)
	}
}

func run() error {
	decimal.MarshalJSONWithoutQuotes = true
	cfg := config.Load()
	logger.Setup(cfg.AppEnv)
	if err := cfg.Validate(); err != nil {
		logger.Error("invalid application configuration", "error", err.Error())
		return err
	}

	signer, err := token.NewSigner(cfg.JWTSigningKey, cfg.IsDevOrTest())
	if err != nil {
		logger.Error("invalid JWT signing configuration", "error", err.Error())
		return err
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	stopTracing, err := tracing.Setup(ctx, "bridgecare-api", cfg.OTLPTracesEndpoint)
	if err != nil {
		logger.Error("tracing initialization failed")
		return err
	}
	defer func() {
		stopCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if err := stopTracing(stopCtx); err != nil {
			logger.Warn("tracing shutdown failed")
		}
	}()

	pgPool, redisClient, err := initDependencies(ctx, cfg)
	if err != nil {
		return err
	}
	defer pgPool.Close()
	defer func() {
		if err := redisClient.Close(); err != nil {
			logger.Warn("redis close error")
		}
	}()

	handlers, stopHubs := wireDomains(ctx, cfg, pgPool, redisClient, signer)
	defer stopHubs()
	stopEvents, err := events.Start(ctx, pgPool, cfg.NATSURL, handlers.subscriptions...)
	if err != nil {
		logger.Error("application events initialization failed")
		return err
	}
	defer stopEvents()
	billingCtx, cancelBilling := context.WithCancel(ctx)
	billingDone := make(chan struct{})
	notifyDone := make(chan struct{})
	go func() { defer close(notifyDone); handlers.notifier.Run(billingCtx) }()
	go func() {
		defer close(billingDone)
		handlers.billing.RunBilling(billingCtx)
	}()
	defer func() {
		cancelBilling()
		<-billingDone
		<-notifyDone
	}()
	router := buildRouter(cfg, pgPool, redisClient, handlers)
	stopCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	return serveWithGracefulShutdown(stopCtx, cfg.HTTPHost, cfg.HTTPPort, router)
}

func initDependencies(ctx context.Context, cfg *config.Config) (*pgxpool.Pool, *goredis.Client, error) {
	pgPool, err := database.NewPostgresPool(ctx, cfg.DatabaseURL)
	if err != nil {
		logger.Error("postgres initialization failed")
		return nil, nil, err
	}
	logger.Info("postgres connection pool initialized successfully")

	if migErr := database.RunMigrations(ctx, pgPool, "migrations"); migErr != nil {
		pgPool.Close()
		logger.Error("database migrations failed")
		return nil, nil, migErr
	}
	logger.Info("database migrations applied successfully")

	redisClient, err := redis.NewRedisClient(ctx, cfg.RedisURL)
	if err != nil {
		pgPool.Close()
		logger.Error("redis initialization failed")
		return nil, nil, err
	}
	logger.Info("redis client initialized successfully")
	return pgPool, redisClient, nil
}

func wireDomains(ctx context.Context, cfg *config.Config, pgPool *pgxpool.Pool, redisClient *goredis.Client, signer *token.Signer) (*domainHandlers, func()) {
	sender := notification.NewNotificationService(ctx, notification.Config{
		FirebaseCredentialsFile: cfg.FirebaseCredentialsFile,
		SMTPHost:                cfg.SMTPHost,
		SMTPPort:                cfg.SMTPPort,
		SMTPUser:                cfg.SMTPUser,
		SMTPPassword:            cfg.SMTPPassword,
		SMTPFromEmail:           cfg.SMTPFromEmail,
		SMTPFromName:            cfg.SMTPFromName,
	}, pgPool)

	fileStorage := storage.NewFileStorage(cfg.UploadsDir, "/api/v1/uploads", 5*1024*1024)
	consultationRepo := consultation.NewRepository(pgPool)
	storageRepo := storage.NewRepository(pgPool, consultationRepo)
	authService := auth.NewService(auth.NewRepository(pgPool), cfg, redisClient, signer)
	authAudit := audit.NewAuditService(pgPool, "identity")
	authService.SetAuditLogger(authAudit)
	authService.SetFileOwnershipChecker(storageRepo)
	paymentService := payment.NewService(payment.NewRepository(pgPool), cfg, redisClient)
	bookingService := booking.NewService(booking.NewRepository(pgPool), redisClient, paymentService)
	bookingAudit := audit.NewAuditService(pgPool, "booking")
	bookingService.SetAuditLogger(bookingAudit)
	broker := realtime.NewBroker(redisClient)
	consultationService := consultation.NewService(consultationRepo, redisClient, paymentService, broker, cfg)
	wsHub := consultation.NewHub(consultationService, broker, cfg.AllowedOrigins)
	go wsHub.Run()
	ambulanceService := ambulance.NewService(ambulance.NewRepository(pgPool), redisClient, paymentService, broker, cfg)
	ambHub := ambulance.NewHub(ambulanceService, broker, cfg.AllowedOrigins)
	go ambHub.Run()
	subs := append(identitycopy.Subscriptions(), payment.Subscriptions()...)
	subs = append(subs, booking.PaymentSubscription(redisClient), consultation.PaymentSubscription(), ambulance.PaymentSubscription())
	subs = append(subs, reporting.Subscriptions()...)
	subs = append(subs, notificationdomain.Subscriptions()...)

	return &domainHandlers{
			auth:          auth.NewHandler(authService, cfg.CookieSecure, cfg.RefreshTokenExpiryDays),
			authChecker:   authService,
			publicKey:     signer.PublicKey(),
			booking:       booking.NewHandler(bookingService),
			consultation:  consultation.NewHandler(consultationService, wsHub),
			ambulance:     ambulance.NewHandler(ambulanceService, ambHub),
			payment:       payment.NewHandler(paymentService),
			storage:       storage.NewHandler(fileStorage, storageRepo),
			reporting:     reporting.NewHandler(reporting.NewService(reporting.NewRepository(pgPool))),
			notifier:      notificationdomain.NewWorker(pgPool, sender),
			billing:       ambulanceService,
			subscriptions: subs,
		}, func() {
			wsHub.Stop()
			ambHub.Stop()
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

	r.Get(token.JWKSPath, token.NewJWKSHandler(h.publicKey))
	baseAuthMW := middleware.Authenticate(token.NewLocalVerifier(h.publicKey), h.authChecker)
	authMiddleware := withAuthAndIdempotency(baseAuthMW, middleware.Idempotency(redisClient, 24*time.Hour))
	if h.auth != nil {
		h.auth.RegisterRoutes(r, baseAuthMW)
		h.auth.RegisterAdminRoutes(r, authMiddleware)
	}
	if h.booking != nil {
		h.booking.RegisterRoutes(r, authMiddleware)
		h.booking.RegisterAdminRoutes(r, authMiddleware)
	}
	if h.consultation != nil {
		h.consultation.RegisterRoutes(r, authMiddleware)
	}
	if h.ambulance != nil {
		h.ambulance.RegisterRoutes(r, authMiddleware)
		h.ambulance.RegisterAdminRoutes(r, authMiddleware)
	}
	if h.payment != nil {
		h.payment.RegisterRoutes(r, baseAuthMW)
		h.payment.RegisterAdminRoutes(r, authMiddleware)
	}
	if h.storage != nil {
		h.storage.RegisterRoutes(r, baseAuthMW)
	}

	if h.reporting != nil {
		h.reporting.RegisterAdminRoutes(r, authMiddleware)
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

func serveWithGracefulShutdown(ctx context.Context, host, port string, handler http.Handler) error {
	addr := net.JoinHostPort(host, port)
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		logger.Error("listen and serve error", "error", err.Error())
		return err
	}
	server := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	listenDone := make(chan error, 1)
	logger.Info("bridge care HTTP server listening", "addr", addr)
	go func() { listenDone <- server.Serve(listener) }()

	var serveErr error
	select {
	case serveErr = <-listenDone:
	case <-ctx.Done():
	}
	logger.Info("shutting down bridge care HTTP server...")

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		logger.Error("server forced to shutdown", "error", err.Error())
		_ = server.Close()
	}
	if serveErr == nil {
		serveErr = <-listenDone
	}
	if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
		logger.Error("listen and serve error", "error", serveErr.Error())
		return serveErr
	}
	logger.Info("bridge care HTTP server exited gracefully")
	return nil
}
