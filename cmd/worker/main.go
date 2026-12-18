package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/database"
	goredis "github.com/bridge-care/backend/internal/platform/redis"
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

	redisClient, err := goredis.NewRedisClient(ctx, cfg.RedisURL)
	if err != nil {
		log.Fatalf("worker failed to connect redis: %v", err)
	}
	defer func() { _ = redisClient.Close() }()

	log.Printf("bridge care background worker started")

	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	stopChan := make(chan os.Signal, 1)
	signal.Notify(stopChan, os.Interrupt, syscall.SIGTERM)

	for {
		select {
		case <-ticker.C:
			reconcileExpiredBookings(ctx, pgPool)
			reconcileWaitingRoomSLA(ctx, pgPool)
			reconcileEndedConsultations(ctx, pgPool, redisClient)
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

func reconcileWaitingRoomSLA(ctx context.Context, pool *pgxpool.Pool) {
	query := `
		UPDATE consultations
		SET status = 'EXPIRED', updated_at = CURRENT_TIMESTAMP
		WHERE status = 'PAID_WAITING_DOCTOR' AND created_at < NOW() - INTERVAL '10 minutes'
	`
	tag, err := pool.Exec(ctx, query)
	if err != nil {
		log.Printf("worker error reconciling waiting room consultations: %v", err)
		return
	}
	if tag.RowsAffected() > 0 {
		log.Printf("worker expired %d consultations due to waiting room SLA timeout", tag.RowsAffected())
	}
}

func reconcileEndedConsultations(ctx context.Context, pool *pgxpool.Pool, redisClient *redis.Client) {
	warningQuery := `
		SELECT id FROM consultations
		WHERE status = 'ACTIVE'
		  AND actual_started_at <= NOW() - INTERVAL '29 minutes'
		  AND actual_started_at > NOW() - INTERVAL '30 minutes'
	`
	wRows, err := pool.Query(ctx, warningQuery)
	if err == nil {
		for wRows.Next() {
			var id string
			if wRows.Scan(&id) == nil {
				channelName := fmt.Sprintf("consultation:channel:%s", id)
				payload, _ := json.Marshal(map[string]any{
					"consultation_id":   id,
					"remaining_seconds": 60,
					"message":           "Sesi telekonsultasi akan berakhir dalam 60 detik.",
				})
				envelope, _ := json.Marshal(map[string]any{
					"sender_id": "00000000-0000-0000-0000-000000000000",
					"event":     "SESSION_WARNING",
					"payload":   payload,
				})
				_ = redisClient.Publish(ctx, channelName, envelope).Err()
			}
		}
		wRows.Close()
	}

	terminateQuery := `
		SELECT id FROM consultations
		WHERE status = 'ACTIVE' AND actual_started_at <= NOW() - INTERVAL '30 minutes'
	`
	tRows, err := pool.Query(ctx, terminateQuery)
	if err != nil {
		log.Printf("worker query active consultations error: %v", err)
		return
	}
	defer tRows.Close()

	var expiredIDs []string
	for tRows.Next() {
		var id string
		if tRows.Scan(&id) == nil {
			expiredIDs = append(expiredIDs, id)
		}
	}

	for _, idStr := range expiredIDs {
		channelName := fmt.Sprintf("consultation:channel:%s", idStr)
		payload, _ := json.Marshal(map[string]any{
			"consultation_id": idStr,
			"reason":          "MAX_DURATION_REACHED",
			"message":         "Batas waktu telekonsultasi 30 menit telah berakhir.",
		})
		envelope, _ := json.Marshal(map[string]any{
			"sender_id": "00000000-0000-0000-0000-000000000000",
			"event":     "SESSION_TERMINATED",
			"payload":   payload,
		})
		_ = redisClient.Publish(ctx, channelName, envelope).Err()

		updateQuery := `
			UPDATE consultations
			SET status = 'CONSULTATION_ENDED', actual_ended_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
			WHERE id = $1
		`
		_, _ = pool.Exec(ctx, updateQuery, idStr)
	}
}
