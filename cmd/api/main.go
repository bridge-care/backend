package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"

	"github.com/bridge-care/backend/internal/domain/ambulance"
	"github.com/bridge-care/backend/internal/domain/auth"
	"github.com/bridge-care/backend/internal/domain/booking"
	"github.com/bridge-care/backend/internal/domain/consultation"
	"github.com/bridge-care/backend/internal/domain/payment"
	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/platform/redis"
	"github.com/bridge-care/backend/internal/platform/response"
)

func main() {
	cfg := config.Load()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pgPool, err := database.NewPostgresPool(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Printf("warning: postgres pool initialization failed: %v", err)
	} else {
		defer pgPool.Close()
		log.Printf("postgres connection pool initialized successfully")

		if err := database.RunMigrations(ctx, pgPool, "migrations"); err != nil {
			log.Printf("notice: database migrations execution skipped or errored: %v", err)
		} else {
			log.Printf("database migrations applied successfully")
		}
	}

	redisClient, err := redis.NewRedisClient(ctx, cfg.RedisURL)
	if err != nil {
		log.Printf("warning: redis client initialization failed: %v", err)
	} else {
		defer redisClient.Close()
		log.Printf("redis client initialized successfully")
	}

	authRepo := auth.NewRepository(pgPool)
	authService := auth.NewService(authRepo, cfg)
	authHandler := auth.NewHandler(authService)

	paymentRepo := payment.NewRepository(pgPool)
	paymentService := payment.NewService(paymentRepo, cfg, redisClient)
	paymentHandler := payment.NewHandler(paymentService)

	bookingRepo := booking.NewRepository(pgPool)
	bookingService := booking.NewService(bookingRepo, redisClient, paymentService)
	bookingHandler := booking.NewHandler(bookingService)

	consultationRepo := consultation.NewRepository(pgPool)
	consultationService := consultation.NewService(consultationRepo, redisClient)
	wsHub := consultation.NewHub(consultationService)
	go wsHub.Run()
	consultationHandler := consultation.NewHandler(consultationService, wsHub)

	ambulanceRepo := ambulance.NewRepository(pgPool)
	ambulanceService := ambulance.NewService(ambulanceRepo)
	ambulanceHandler := ambulance.NewHandler(ambulanceService)

	r := chi.NewRouter()

	r.Use(middleware.Logger)
	r.Use(chimiddleware.Recoverer)
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins:   cfg.AllowedOrigins,
		AllowedMethods:   []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type", "X-CSRF-Token"},
		ExposedHeaders:   []string{"Link", "Set-Cookie"},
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

	authMiddleware := middleware.Authenticate(cfg.JWTSecret)

	authHandler.RegisterRoutes(r, authMiddleware)
	bookingHandler.RegisterRoutes(r, authMiddleware)
	consultationHandler.RegisterRoutes(r, authMiddleware)
	ambulanceHandler.RegisterRoutes(r, authMiddleware)
	paymentHandler.RegisterRoutes(r, authMiddleware)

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
		log.Printf("bridge care HTTP server listening on port %s", cfg.HTTPPort)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("listen and serve error: %v", err)
		}
	}()

	<-stopChan
	log.Printf("shutting down bridge care HTTP server...")

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()

	if err := server.Shutdown(shutdownCtx); err != nil {
		log.Fatalf("server forced to shutdown: %v", err)
	}

	log.Printf("bridge care HTTP server exited gracefully")
}
