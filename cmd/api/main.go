package main

import (
	"context"
	"errors"
	"net/http"
	"os"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"
	goredis "github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"

	paymentcontract "github.com/bridge-care/backend/internal/contracts/payment"
	"github.com/bridge-care/backend/internal/platform/clientip"
	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/events"
	"github.com/bridge-care/backend/internal/platform/logger"
	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/platform/paymentclient"
	"github.com/bridge-care/backend/internal/platform/response"
	"github.com/bridge-care/backend/internal/platform/servicehost"
	"github.com/bridge-care/backend/internal/platform/sessionstate"
	"github.com/bridge-care/backend/internal/platform/swagger"
	"github.com/bridge-care/backend/internal/platform/token"
	"github.com/bridge-care/backend/services/ambulance"
	"github.com/bridge-care/backend/services/booking"
	"github.com/bridge-care/backend/services/consultation"
	"github.com/bridge-care/backend/services/identity"
	"github.com/bridge-care/backend/services/notification"
	"github.com/bridge-care/backend/services/payment"
	"github.com/bridge-care/backend/services/reporting"
)

const appVersion = "0.1.0"

type domainHandlers struct {
	identity      func(chi.Router)
	auth          func(http.Handler) http.Handler
	booking       func(chi.Router)
	consultation  func(chi.Router)
	ambulance     func(chi.Router)
	payment       *payment.Handler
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
	accounts := identity.New(pgPool, redisClient, cfg, signer)
	subs := accounts.Subscriptions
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
	baseAuth := middleware.Authenticate(token.NewLocalVerifier(signer.PublicKey()), sessionstate.New(redisClient))
	bookings := booking.New(pgPool, redisClient, cfg, baseAuth, initiator)
	subs = append(subs, bookings.Subscriptions...)
	ambulances := ambulance.New(pgPool, redisClient, cfg, baseAuth, initiator)
	subs = append(subs, ambulances.Subscriptions...)
	consultations := consultation.New(pgPool, redisClient, cfg, baseAuth, initiator)
	subs = append(subs, consultations.Subscriptions...)
	reports := reporting.New(pgPool, baseAuth)
	notify := notification.New(pgPool, cfg, nil)
	subs = append(subs, reports.Subscriptions...)
	subs = append(subs, notify.Subscriptions...)
	jobs := append(notify.Jobs, bookings.Jobs...)
	jobs = append(jobs, ambulances.Jobs...)
	jobs = append(jobs, consultations.Jobs...)
	jobs = append(jobs, paymentJobs...)

	return &domainHandlers{
		identity:      accounts.Routes,
		auth:          baseAuth,
		booking:       bookings.Routes,
		consultation:  consultations.Routes,
		ambulance:     ambulances.Routes,
		payment:       paymentHandler,
		reporting:     reports.Routes,
		jobs:          jobs,
		subscriptions: subs,
	}
}

func buildRouter(cfg *config.Config, pgPool *pgxpool.Pool, redisClient *goredis.Client, h *domainHandlers) *chi.Mux {
	r := chi.NewRouter()
	r.Use(clientip.Middleware(cfg.TrustedProxies))
	r.Use(middleware.RequestID)
	r.Use(middleware.SecurityHeaders(cfg.CookieSecure))
	r.Use(middleware.MaxJSONBody(1 << 20))
	r.Use(middleware.Logger)
	r.Use(chimiddleware.Recoverer)
	r.Use(middleware.CORS(cfg.AllowedOrigins))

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
	swagger.RegisterRoutes(r, cfg.SwaggerEnabled)

	if h == nil {
		return r
	}

	baseAuthMW := h.auth
	authMiddleware := servicehost.OrderIdempotency(baseAuthMW, redisClient, "/api/v1/admin/refunds")
	if h.identity != nil {
		h.identity(r)
	}
	if h.booking != nil {
		h.booking(r)
	}
	if h.consultation != nil {
		h.consultation(r)
	}
	if h.ambulance != nil {
		h.ambulance(r)
	}
	if h.payment != nil {
		h.payment.RegisterRoutes(r, baseAuthMW)
		h.payment.RegisterAdminRoutes(r, authMiddleware)
	}

	if h.reporting != nil {
		h.reporting(r)
	}
	return r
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
