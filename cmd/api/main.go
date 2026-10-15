package main

import (
	"context"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
	httpSwagger "github.com/swaggo/http-swagger/v2"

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

func main() {
	cfg := config.Load()
	logger.Setup(cfg.AppEnv)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pgPool, err := database.NewPostgresPool(ctx, cfg.DatabaseURL)
	if err != nil {
		logger.Warn("postgres pool initialization failed", "error", err.Error())
	} else {
		defer pgPool.Close()
		logger.Info("postgres connection pool initialized successfully")

		if err := database.RunMigrations(ctx, pgPool, "migrations"); err != nil {
			logger.Warn("database migrations execution skipped or errored", "error", err.Error())
		} else {
			logger.Info("database migrations applied successfully")
		}
	}

	redisClient, err := redis.NewRedisClient(ctx, cfg.RedisURL)
	if err != nil {
		logger.Warn("redis client initialization failed", "error", err.Error())
	} else {
		defer redisClient.Close()
		logger.Info("redis client initialized successfully")
	}

	auditService := audit.NewAuditService(pgPool)

	notifCfg := notification.Config{
		FirebaseCredentialsFile: cfg.FirebaseCredentialsFile,
		SMTPHost:                cfg.SMTPHost,
		SMTPPort:                cfg.SMTPPort,
		SMTPUser:                cfg.SMTPUser,
		SMTPPassword:            cfg.SMTPPassword,
		SMTPFromEmail:           cfg.SMTPFromEmail,
		SMTPFromName:            cfg.SMTPFromName,
	}
	notifService := notification.NewNotificationService(ctx, notifCfg, pgPool)
	_ = notifService

	fileStorage := storage.NewFileStorage(cfg.UploadsDir, "/uploads", 5*1024*1024)
	storageHandler := storage.NewHandler(fileStorage)

	authRepo := auth.NewRepository(pgPool)
	authService := auth.NewService(authRepo, cfg)
	authHandler := auth.NewHandler(authService)

	paymentRepo := payment.NewRepository(pgPool)
	paymentService := payment.NewService(paymentRepo, cfg, redisClient)
	paymentHandler := payment.NewHandler(paymentService)

	bookingRepo := booking.NewRepository(pgPool)
	bookingService := booking.NewService(bookingRepo, redisClient, paymentService)
	bookingHandler := booking.NewHandler(bookingService)

	realtimeBroker := realtime.NewBroker(redisClient)

	consultationRepo := consultation.NewRepository(pgPool)
	consultationService := consultation.NewService(consultationRepo, redisClient)
	wsHub := consultation.NewHub(consultationService, realtimeBroker)
	go wsHub.Run()
	consultationHandler := consultation.NewHandler(consultationService, wsHub)

	ambulanceRepo := ambulance.NewRepository(pgPool)
	ambulanceService := ambulance.NewService(ambulanceRepo)
	ambulanceHandler := ambulance.NewHandler(ambulanceService)

	r := chi.NewRouter()

	r.Use(middleware.RequestID)
	r.Use(middleware.Logger)
	r.Use(chimiddleware.Recoverer)
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins:   cfg.AllowedOrigins,
		AllowedMethods:   []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type", "X-CSRF-Token", "X-Request-ID"},
		ExposedHeaders:   []string{"Link", "Set-Cookie", "X-Request-ID"},
		AllowCredentials: true,
		MaxAge:           300,
	}))

	r.Get("/api/v1/health", func(w http.ResponseWriter, r *http.Request) {
		pgStatus := "up"
		if pgPool == nil || pgPool.Ping(r.Context()) != nil {
			pgStatus = "down"
		}
		redisStatus := "up"
		if redisClient == nil || redisClient.Ping(r.Context()).Err() != nil {
			redisStatus = "down"
		}

		response.Success(w, http.StatusOK, "Bridge Care API is healthy", map[string]any{
			"postgres": pgStatus,
			"redis":    redisStatus,
			"version":  "1.0.0",
		})
	})

	r.Get("/swagger/doc.json", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "docs/swagger/swagger.json")
	})
	r.Get("/swagger", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/swagger/index.html", http.StatusMovedPermanently)
	})
	r.Get("/swagger/*", httpSwagger.Handler(httpSwagger.URL("/swagger/doc.json")))

	authMiddleware := middleware.Authenticate(cfg.JWTSecret)

	authHandler.RegisterRoutes(r, authMiddleware)
	bookingHandler.RegisterRoutes(r, authMiddleware)
	consultationHandler.RegisterRoutes(r, authMiddleware)
	ambulanceHandler.RegisterRoutes(r, authMiddleware)
	paymentHandler.RegisterRoutes(r, authMiddleware)
	storageHandler.RegisterRoutes(r, authMiddleware)

	r.Route("/api/v1/admin/audit-logs", func(sub chi.Router) {
		sub.Use(authMiddleware, middleware.RequireRole("ADMIN"))
		sub.Get("/", func(w http.ResponseWriter, r *http.Request) {
			limit := 50
			offset := 0
			if val := r.URL.Query().Get("limit"); val != "" {
				if parsed, err := strconv.Atoi(val); err == nil && parsed > 0 {
					limit = parsed
				}
			}
			if val := r.URL.Query().Get("offset"); val != "" {
				if parsed, err := strconv.Atoi(val); err == nil && parsed >= 0 {
					offset = parsed
				}
			}
			records, err := auditService.List(r.Context(), limit, offset)
			if err != nil {
				response.Error(w, http.StatusInternalServerError, "AUDIT_QUERY_FAILED", err.Error(), nil)
				return
			}
			response.Success(w, http.StatusOK, "Audit logs retrieved", records)
		})
	})

	server := &http.Server{
		Addr:         ":" + cfg.HTTPPort,
		Handler:      r,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	stopChan := make(chan os.Signal, 1)
	signal.Notify(stopChan, os.Interrupt, syscall.SIGTERM)

	go func() {
		logger.Info("bridge care HTTP server listening", "port", cfg.HTTPPort)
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
