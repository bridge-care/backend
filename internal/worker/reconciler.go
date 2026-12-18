package worker

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/domain/consultation"
)

const ledgerAdvisoryLockID int64 = 99112233

type expiredBookingSlot struct {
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
	var slot expiredBookingSlot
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
		for cursor := s.start.UTC(); cursor.Before(s.end.UTC()); cursor = cursor.Add(time.Hour) {
			key := fmt.Sprintf("lock:slot:%s:%d", s.providerID.String(), cursor.Unix())
			_ = r.redis.Del(ctx, key).Err()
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
		SELECT c.id, c.consultation_code, c.price, p.id, p.order_id
		FROM consultations c
		LEFT JOIN payments p ON p.consultation_id = c.id
		WHERE c.status = 'PAID_WAITING_DOCTOR'
		  AND GREATEST(c.scheduled_start, COALESCE(p.settlement_time, c.updated_at)) <= NOW() - INTERVAL '10 minutes'
		FOR UPDATE OF c SKIP LOCKED
	`)
	if err != nil {
		slog.Error("worker_query_waiting_room_sla_failed", slog.String("error", err.Error()))
		return
	}

	type slaItem struct {
		id        uuid.UUID
		code      string
		price     decimal.Decimal
		paymentID *uuid.UUID
		orderID   *string
	}
	items := make([]slaItem, 0)
	for rows.Next() {
		var it slaItem
		if scanErr := rows.Scan(&it.id, &it.code, &it.price, &it.paymentID, &it.orderID); scanErr != nil {
			rows.Close()
			slog.Error("worker_scan_waiting_room_sla_failed", slog.String("error", scanErr.Error()))
			return
		}
		items = append(items, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return
	}
	if len(items) == 0 {
		return
	}

	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", ledgerAdvisoryLockID); err != nil {
		slog.Error("worker_acquire_ledger_lock_failed", slog.String("error", err.Error()))
		return
	}

	for _, it := range items {
		if _, err := tx.Exec(ctx, `
			UPDATE consultations
			SET status = 'REQUIRES_REFUND', updated_at = CURRENT_TIMESTAMP
			WHERE id = $1
		`, it.id); err != nil {
			slog.Error("worker_mark_requires_refund_failed", slog.String("consultation_id", it.id.String()), slog.String("error", err.Error()))
			return
		}
		ord := "ORDER-" + it.code
		if it.orderID != nil && *it.orderID != "" {
			ord = *it.orderID
		}
		if err := appendCompensationLedgerTx(ctx, tx, it.paymentID, ord, it.price); err != nil {
			slog.Error("worker_append_sla_ledger_failed", slog.String("order_id", ord), slog.String("error", err.Error()))
			return
		}
	}

	if err := tx.Commit(ctx); err != nil {
		slog.Error("worker_commit_waiting_room_sla_failed", slog.String("error", err.Error()))
		return
	}
	slog.Info("worker_reconciled_waiting_room_sla", slog.Int("refund_required_count", len(items)))
}

func appendCompensationLedgerTx(ctx context.Context, tx pgx.Tx, paymentID *uuid.UUID, orderID string, amount decimal.Decimal) error {
	var prevBalance decimal.Decimal
	if err := tx.QueryRow(
		ctx,
		"SELECT COALESCE((SELECT balance_after FROM financial_ledger_entries ORDER BY created_at DESC, id DESC LIMIT 1), 0)",
	).Scan(&prevBalance); err != nil {
		return err
	}
	nextBalance := prevBalance.Add(amount)
	_, err := tx.Exec(ctx, `
		INSERT INTO financial_ledger_entries (id, payment_id, order_id, entry_type, amount, balance_after, reason_code, description, created_at)
		VALUES ($1, $2, $3, 'CREDIT', $4, $5, 'WAITING_ROOM_SLA_TIMEOUT', $6, CURRENT_TIMESTAMP)
	`, uuid.New(), paymentID, orderID, amount, nextBalance, "Kompensasi ruang tunggu telekonsultasi melewati batas 10 menit")
	return err
}
