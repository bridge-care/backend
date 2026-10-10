package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/platform/redis"
)

func main() {
	cfg := config.Load()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pgPool, err := database.NewPostgresPool(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Fatalf("worker failed to connect postgres: %v", err)
	}
	defer pgPool.Close()

	redisClient, err := redis.NewRedisClient(ctx, cfg.RedisURL)
	if err != nil {
		log.Fatalf("worker failed to connect redis: %v", err)
	}
	defer redisClient.Close()

	log.Printf("bridge care background worker started")

	ticker := time.NewTicker(60 * time.Second)
	defer ticker.Stop()

	stopChan := make(chan os.Signal, 1)
	signal.Notify(stopChan, os.Interrupt, syscall.SIGTERM)

	for {
		select {
		case <-ticker.C:
			reconcileExpiredBookings(ctx, pgPool)
			reconcileEndedConsultations(ctx, pgPool)
		case <-stopChan:
			log.Printf("shutting down bridge care background worker...")
			return
		}
	}
}

func reconcileExpiredBookings(ctx context.Context, pool *pgxpool.Pool) {
	query := `
		UPDATE home_care_bookings
		SET status = 'EXPIRED', updated_at = CURRENT_TIMESTAMP
		WHERE status = 'PENDING_PAYMENT' AND created_at < NOW() - INTERVAL '15 minutes'
	`
	tag, err := pool.Exec(ctx, query)
	if err != nil {
		log.Printf("worker error reconciling expired bookings: %v", err)
		return
	}
	if tag.RowsAffected() > 0 {
		log.Printf("worker expired %d pending home care bookings", tag.RowsAffected())
	}
}

func reconcileEndedConsultations(ctx context.Context, pool *pgxpool.Pool) {
	query := `
		UPDATE consultations
		SET status = 'CONSULTATION_ENDED', actual_ended_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
		WHERE status = 'ACTIVE' AND actual_started_at < NOW() - INTERVAL '30 minutes'
	`
	tag, err := pool.Exec(ctx, query)
	if err != nil {
		log.Printf("worker error reconciling consultations: %v", err)
		return
	}
	if tag.RowsAffected() > 0 {
		log.Printf("worker ended %d consultations exceeding duration", tag.RowsAffected())
	}
}
