package main

import (
	"context"
	"crypto/ed25519"
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
	"github.com/jackc/pgx/v5/pgxpool"
	goredis "github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"
	httpSwagger "github.com/swaggo/http-swagger/v2"

	paymentcontract "github.com/bridge-care/backend/internal/contracts/payment"
	"github.com/bridge-care/backend/internal/domain/ambulance"
	"github.com/bridge-care/backend/internal/domain/auth"
	"github.com/bridge-care/backend/internal/domain/booking"
	"github.com/bridge-care/backend/internal/domain/consultation"
	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/events"
	"github.com/bridge-care/backend/internal/platform/identitycopy"
	"github.com/bridge-care/backend/internal/platform/logger"
	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/platform/paymentclient"
	"github.com/bridge-care/backend/internal/platform/realtime"
	"github.com/bridge-care/backend/internal/platform/response"
	"github.com/bridge-care/backend/internal/platform/servicehost"
	"github.com/bridge-care/backend/internal/platform/storage"
	"github.com/bridge-care/backend/internal/platform/token"
	"github.com/bridge-care/backend/services/notification"
	"github.com/bridge-care/backend/services/payment"
	"github.com/bridge-care/backend/services/reporting"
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
	reporting     func(chi.Router)
	jobs          []func(context.Context)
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

	var initiator paymentcontract.Initiator
	if cfg.PaymentGRPCAddr != "" {
		client, err := paymentclient.New(cfg.PaymentGRPCAddr, cfg.PaymentTokens)
		if err != nil {
			logger.Error("payment gRPC client initialization failed")
			return err
		}
		defer func() { _ = client.Close() }()
		initiator = client
	}

	err = servicehost.Run("api", os.DirFS("migrations"), cfg, func(pool *pgxpool.Pool, cache *goredis.Client, _ func(context.Context) error) (http.Handler, servicehost.Module) {
		handlers := wireDomains(cfg, pool, cache, signer, initiator)
		return buildRouter(cfg, pool, cache, handlers), servicehost.Module{Subscriptions: handlers.subscriptions, Jobs: handlers.jobs}
	})
	if err != nil {
		logger.Error("API startup or shutdown failed", "error", err.Error())
	}
	return err
}

func wireDomains(cfg *config.Config, pgPool *pgxpool.Pool, redisClient *goredis.Client, signer *token.Signer, initiator paymentcontract.Initiator) *domainHandlers {

	fileStorage := storage.NewFileStorage(cfg.UploadsDir, "/api/v1/uploads", 5*1024*1024)
	consultationRepo := consultation.NewRepository(pgPool)
	storageRepo := storage.NewRepository(pgPool, consultationRepo)
	authService := auth.NewService(auth.NewRepository(pgPool), cfg, redisClient, signer)
	authAudit := audit.NewAuditService(pgPool, "identity")
	authService.SetAuditLogger(authAudit)
	authService.SetFileOwnershipChecker(storageRepo)

	subs := identitycopy.Subscriptions()
	var paymentHandler *payment.Handler
	var paymentJobs []func(context.Context)
	if initiator == nil {
		repo := payment.NewRepository(pgPool)
		local := payment.NewService(repo, cfg, redisClient)
		initiator = local
		paymentHandler = payment.NewHandler(local)
		subs = append(subs, payment.Subscriptions()...)
		paymentJobs = append(paymentJobs, repo.RunReconciliation)
	}
	bookingService := booking.NewService(booking.NewRepository(pgPool), redisClient, initiator)
	bookingAudit := audit.NewAuditService(pgPool, "booking")
	bookingService.SetAuditLogger(bookingAudit)
	broker := realtime.NewBroker(redisClient)
	consultationService := consultation.NewService(consultationRepo, redisClient, initiator, broker, cfg)
	wsHub := consultation.NewHub(consultationService, broker, cfg.AllowedOrigins)
	ambulanceService := ambulance.NewService(ambulance.NewRepository(pgPool), redisClient, initiator, broker, cfg)
	ambHub := ambulance.NewHub(ambulanceService, broker, cfg.AllowedOrigins)
	subs = append(subs, booking.PaymentSubscription(redisClient), consultation.PaymentSubscription(), ambulance.PaymentSubscription())
	baseAuth := middleware.Authenticate(token.NewLocalVerifier(signer.PublicKey()), authService)
	reports := reporting.New(pgPool, baseAuth)
	notify := notification.New(pgPool, cfg, nil)
	subs = append(subs, reports.Subscriptions...)
	subs = append(subs, notify.Subscriptions...)
	jobs := append(notify.Jobs, ambulanceService.RunBilling, func(ctx context.Context) {
		go wsHub.Run()
		go ambHub.Run()
		<-ctx.Done()
		wsHub.Stop()
		ambHub.Stop()
	})

	jobs = append(jobs, paymentJobs...)

	return &domainHandlers{
		auth:          auth.NewHandler(authService, cfg.CookieSecure, cfg.RefreshTokenExpiryDays),
		authChecker:   authService,
		publicKey:     signer.PublicKey(),
		booking:       booking.NewHandler(bookingService),
		consultation:  consultation.NewHandler(consultationService, wsHub),
		ambulance:     ambulance.NewHandler(ambulanceService, ambHub),
		payment:       paymentHandler,
		storage:       storage.NewHandler(fileStorage, storageRepo),
		reporting:     reports.Routes,
		jobs:          jobs,
		subscriptions: subs,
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

	r.Get(servicehost.HealthPath, newHealthHandler(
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
		h.reporting(r)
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
