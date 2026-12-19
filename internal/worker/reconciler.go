package worker

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	goredis "github.com/redis/go-redis/v9"

	"github.com/bridge-care/backend/internal/domain/consultation"
)

var deleteOwnedSlotLockScript = goredis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
	return redis.call("DEL", KEYS[1])
end
return 0
`)

type expiredBookingSlot struct {
	bookingID  uuid.UUID
	providerID uuid.UUID
	start      time.Time
	end        time.Time
}

func (r *Runner) RunReconciliation(ctx context.Context) {
	if r.pool == nil {
		return
	}
	r.SyncActiveConsultationsToZSet(ctx)
	r.ReconcileExpiredPayments(ctx)
	r.ReconcileWaitingRoomSLA(ctx)
}

func (r *Runner) SyncActiveConsultationsToZSet(ctx context.Context) {
	if r.redis == nil || r.pool == nil {
		return
	}
	rows, err := r.pool.Query(ctx, `
		SELECT id, actual_started_at, max_duration_seconds
		FROM consultations
		WHERE status = 'ACTIVE' AND actual_started_at IS NOT NULL
	`)
	if err != nil {
		slog.Error("worker_sync_active_consultations_failed", slog.String("error", err.Error()))
		return
	}
	defer rows.Close()

	for rows.Next() {
		var id uuid.UUID
		var startedAt time.Time
		var maxDur int
		if scanErr := rows.Scan(&id, &startedAt, &maxDur); scanErr == nil {
			consultation.ScheduleSessionTimers(ctx, r.redis, id, startedAt, maxDur)
		}
	}
}

func (r *Runner) ReconcileExpiredPayments(ctx context.Context) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		slog.Error("worker_begin_expired_payments_tx_failed", slog.String("error", err.Error()))
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	slots, expiredCount, err := expireDuePaymentsTx(ctx, tx)
	if err != nil {
		slog.Error("worker_reconcile_expired_payments_failed", slog.String("error", err.Error()))
		return
	}
	orphanExpired, err := expireOrphanPendingOrdersTx(ctx, tx)
	if err != nil {
		slog.Error("worker_reconcile_orphan_orders_failed", slog.String("error", err.Error()))
		return
	}
	if err := tx.Commit(ctx); err != nil {
		slog.Error("worker_commit_expired_payments_failed", slog.String("error", err.Error()))
		return
	}

	r.releaseExpiredSlotLocks(ctx, slots)
	if expiredCount > 0 || orphanExpired > 0 {
		slog.Info("worker_reconciled_expired_payments", slog.Int("payments", expiredCount), slog.Int("orphans", orphanExpired))
	}
}

func expireDuePaymentsTx(ctx context.Context, tx pgx.Tx) ([]expiredBookingSlot, int, error) {
	rows, err := tx.Query(ctx, `
		SELECT id, booking_id, consultation_id
		FROM payments
		WHERE transaction_status = 'PENDING'
		  AND expiry_time < CURRENT_TIMESTAMP
		FOR UPDATE SKIP LOCKED
	`)
	if err != nil {
		return nil, 0, err
	}
	type duePayment struct {
		id             uuid.UUID
		bookingID      *uuid.UUID
		consultationID *uuid.UUID
	}
	dueList := make([]duePayment, 0)
	for rows.Next() {
		var p duePayment
		if scanErr := rows.Scan(&p.id, &p.bookingID, &p.consultationID); scanErr != nil {
			rows.Close()
			return nil, 0, scanErr
		}
		dueList = append(dueList, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}

	var slots []expiredBookingSlot
	for _, p := range dueList {
		if _, err := tx.Exec(ctx, `
			UPDATE payments
			SET transaction_status = 'EXPIRE', updated_at = CURRENT_TIMESTAMP
			WHERE id = $1
		`, p.id); err != nil {
			return nil, 0, err
		}
		if p.bookingID != nil {
			slot, hasSlot, err := expireBookingTx(ctx, tx, *p.bookingID)
			if err != nil {
				return nil, 0, err
			}
			if hasSlot {
				slots = append(slots, slot)
			}
		}
		if p.consultationID != nil {
			if _, err := tx.Exec(ctx, `
				UPDATE consultations
				SET status = 'EXPIRED', updated_at = CURRENT_TIMESTAMP
				WHERE id = $1 AND status = 'PENDING_PAYMENT'
			`, *p.consultationID); err != nil {
				return nil, 0, err
			}
		}
	}
	return slots, len(dueList), nil
}

func expireBookingTx(ctx context.Context, tx pgx.Tx, bookingID uuid.UUID) (expiredBookingSlot, bool, error) {
	slot := expiredBookingSlot{bookingID: bookingID}
	err := tx.QueryRow(ctx, `
		UPDATE home_care_bookings
		SET status = 'EXPIRED', updated_at = CURRENT_TIMESTAMP
		WHERE id = $1 AND status = 'PENDING_PAYMENT'
		RETURNING healthcare_provider_id, lower(booking_period), upper(booking_period)
	`, bookingID).Scan(&slot.providerID, &slot.start, &slot.end)
	if err != nil {
		if err == pgx.ErrNoRows {
			return expiredBookingSlot{}, false, nil
		}
		return expiredBookingSlot{}, false, err
	}
	return slot, true, nil
}

func expireOrphanPendingOrdersTx(ctx context.Context, tx pgx.Tx) (int, error) {
	bTag, err := tx.Exec(ctx, `
		UPDATE home_care_bookings b
		SET status = 'EXPIRED', updated_at = CURRENT_TIMESTAMP
		WHERE b.status = 'PENDING_PAYMENT'
		  AND b.created_at < NOW() - INTERVAL '15 minutes'
		  AND NOT EXISTS (SELECT 1 FROM payments p WHERE p.booking_id = b.id)
	`)
	if err != nil {
		return 0, err
	}
	cTag, err := tx.Exec(ctx, `
		UPDATE consultations c
		SET status = 'EXPIRED', updated_at = CURRENT_TIMESTAMP
		WHERE c.status = 'PENDING_PAYMENT'
		  AND c.created_at < NOW() - INTERVAL '15 minutes'
		  AND NOT EXISTS (SELECT 1 FROM payments p WHERE p.consultation_id = c.id)
	`)
	if err != nil {
		return 0, err
	}
	return int(bTag.RowsAffected() + cTag.RowsAffected()), nil
}

func (r *Runner) releaseExpiredSlotLocks(ctx context.Context, slots []expiredBookingSlot) {
	if r.redis == nil || len(slots) == 0 {
		return
	}
	for _, s := range slots {
		ownerVal := s.bookingID.String()
		for cursor := s.start.UTC(); cursor.Before(s.end.UTC()); cursor = cursor.Add(time.Hour) {
			key := fmt.Sprintf("lock:slot:%s:%d", s.providerID.String(), cursor.Unix())
			_ = deleteOwnedSlotLockScript.Run(ctx, r.redis, []string{key}, ownerVal).Err()
		}
	}
}

func (r *Runner) ReconcileWaitingRoomSLA(ctx context.Context) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		slog.Error("worker_begin_waiting_room_sla_tx_failed", slog.String("error", err.Error()))
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx, `
		SELECT c.id
		FROM consultations c
		LEFT JOIN LATERAL (
			SELECT settlement_time
			FROM payments
			WHERE consultation_id = c.id
			  AND transaction_status IN ('SETTLEMENT', 'CAPTURE')
			ORDER BY settlement_time DESC NULLS LAST, created_at DESC
			LIMIT 1
		) p ON TRUE
		WHERE c.status = 'PAID_WAITING_DOCTOR'
		  AND GREATEST(c.scheduled_start, COALESCE(p.settlement_time, c.updated_at)) <= NOW() - INTERVAL '10 minutes'
		FOR UPDATE OF c SKIP LOCKED
	`)
	if err != nil {
		slog.Error("worker_query_waiting_room_sla_failed", slog.String("error", err.Error()))
		return
	}

	ids := make([]uuid.UUID, 0)
	for rows.Next() {
		var id uuid.UUID
		if scanErr := rows.Scan(&id); scanErr != nil {
			rows.Close()
			slog.Error("worker_scan_waiting_room_sla_failed", slog.String("error", scanErr.Error()))
			return
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return
	}
	if len(ids) == 0 {
		return
	}

	for _, id := range ids {
		if _, err := tx.Exec(ctx, `
			UPDATE consultations
			SET status = 'REQUIRES_REFUND', updated_at = CURRENT_TIMESTAMP
			WHERE id = $1
		`, id); err != nil {
			slog.Error("worker_mark_requires_refund_failed", slog.String("consultation_id", id.String()), slog.String("error", err.Error()))
			return
		}
	}

	if err := tx.Commit(ctx); err != nil {
		slog.Error("worker_commit_waiting_room_sla_failed", slog.String("error", err.Error()))
		return
	}
	slog.Info("worker_reconciled_waiting_room_sla", slog.Int("refund_required_count", len(ids)))
}
