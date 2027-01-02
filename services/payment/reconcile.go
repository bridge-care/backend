package payment

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bridge-care/backend/internal/platform/ordersaga"
)

func (r *Repository) RunReconciliation(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := r.ExpirePending(ctx); err != nil && ctx.Err() == nil {
			slog.Error("payment_expiry_failed", "error", err.Error())
		}
		if err := r.ReannounceSettlements(ctx); err != nil && ctx.Err() == nil {
			slog.Error("payment_reannouncement_failed", "error", err.Error())
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (r *Repository) ExpirePending(ctx context.Context) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			WITH due AS (
				SELECT id FROM payments WHERE transaction_status = 'PENDING' AND expiry_time <= CURRENT_TIMESTAMP
				AND (ambulance_request_id IS NULL OR payment_token IS NOT NULL)
				ORDER BY expiry_time, id LIMIT 100 FOR UPDATE SKIP LOCKED
			)
			UPDATE payments p SET transaction_status = 'EXPIRE' FROM due WHERE p.id = due.id
			RETURNING p.order_id, p.booking_id, p.consultation_id, p.ambulance_request_id
		`)
		if err != nil {
			return err
		}
		targets, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (ordersaga.Target, error) {
			var p Payment
			err := row.Scan(&p.OrderID, &p.BookingID, &p.ConsultationID, &p.AmbulanceRequestID)
			return p.target(), err
		})
		if err != nil {
			return err
		}
		for _, target := range targets {
			if err := ordersaga.AppendPayment(ctx, tx, target.OrderID, ordersaga.Closed, ordersaga.Closure{Target: target, Reason: "EXPIRED"}); err != nil {
				return err
			}
		}
		return nil
	})
}

func (r *Repository) ReannounceSettlements(ctx context.Context) error {
	var sent []string
	err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT p.order_id, p.booking_id, p.consultation_id, p.ambulance_request_id, p.gross_amount, COALESCE(p.settlement_time, p.updated_at)
			FROM payments p LEFT JOIN payment_orders o
			ON o.order_ref = COALESCE(p.booking_id, p.consultation_id, p.ambulance_request_id)
			AND o.order_type = CASE WHEN p.booking_id IS NOT NULL THEN 'BOOKING' WHEN p.consultation_id IS NOT NULL THEN 'CONSULTATION' ELSE 'AMBULANCE' END
			WHERE p.transaction_status IN ('SETTLEMENT', 'CAPTURE')
			AND o.paid_at IS NULL
			AND COALESCE(p.settlement_announced_at, p.settlement_time, p.updated_at) <= CURRENT_TIMESTAMP
			    - LEAST(1440, 2 << LEAST(p.settlement_retry_count, 10)) * INTERVAL '1 minute'
			ORDER BY COALESCE(p.settlement_announced_at, p.settlement_time, p.updated_at), p.order_id LIMIT 100 FOR UPDATE OF p SKIP LOCKED
		`)
		if err != nil {
			return err
		}
		settled, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (ordersaga.Settlement, error) {
			var p Payment
			var at time.Time
			err := row.Scan(&p.OrderID, &p.BookingID, &p.ConsultationID, &p.AmbulanceRequestID, &p.GrossAmount, &at)
			return ordersaga.Settlement{Target: p.target(), Amount: p.GrossAmount, At: at, Reannounced: true}, err
		})
		if err != nil {
			return err
		}
		for _, item := range settled {
			if err := ordersaga.AppendPayment(ctx, tx, item.OrderID, ordersaga.Settled, item); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE payments SET settlement_announced_at = clock_timestamp(), settlement_retry_count = settlement_retry_count + 1 WHERE order_id = $1`, item.OrderID); err != nil {
				return err
			}
			sent = append(sent, item.OrderID)
		}
		return nil
	})
	if err == nil {
		for _, id := range sent {
			slog.Error("settlement_reply_missing", "order_id", id)
		}
	}
	return err
}
