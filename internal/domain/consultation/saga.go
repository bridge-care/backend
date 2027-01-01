package consultation

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"

	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/platform/events"
	"github.com/bridge-care/backend/internal/platform/ordersaga"
)

func PaymentSubscription(logger audit.Logger) events.Subscription {
	return ordersaga.Consultation.Subscription(ordersaga.AuditChange(logger))
}

func (r *Repository) ExpirePending(ctx context.Context) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		_, err := ordersaga.Consultation.ExpirePending(ctx, tx)
		return err
	})
}

func (r *Repository) ReconcileWaitingRoom(ctx context.Context) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		reason := "WAITING_ROOM_SLA"
		_, err := ordersaga.Consultation.ChangeDue(ctx, tx, `status = 'PAID_WAITING_DOCTOR'
			AND GREATEST(scheduled_start, paid_at) <= CURRENT_TIMESTAMP - INTERVAL '10 minutes'`, "REQUIRES_REFUND", &reason)
		return err
	})
}

func (r *Repository) RestoreSessionTimers(ctx context.Context, redisClient *redis.Client) error {
	rows, err := r.pool.Query(ctx, `SELECT id, actual_started_at, max_duration_seconds FROM consultations WHERE status = 'ACTIVE' AND actual_started_at IS NOT NULL`)
	if err != nil {
		return err
	}
	type activeSession struct {
		id       uuid.UUID
		started  time.Time
		duration int
	}
	sessions, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (activeSession, error) {
		var session activeSession
		err := row.Scan(&session.id, &session.started, &session.duration)
		return session, err
	})
	if err != nil {
		return err
	}
	for _, session := range sessions {
		ScheduleSessionTimers(ctx, redisClient, session.id, session.started, session.duration)
	}
	return nil
}
