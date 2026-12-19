package admin

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

const ledgerLockID int64 = 99112233

func (r *Repository) ListLedgerEntriesCursor(ctx context.Context, orderID, entryType string, cursorTime *time.Time, cursorID *uuid.UUID, limit int) ([]LedgerEntryItem, bool, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, payment_id, order_id, entry_type::text, amount, balance_after, reason_code, description, created_at
		FROM financial_ledger_entries
		WHERE ($1 = '' OR order_id = $1)
		  AND ($2 = '' OR entry_type::text = $2)
		  AND ($3::timestamptz IS NULL OR $4::uuid IS NULL OR (created_at, id) < ($3, $4::uuid))
		ORDER BY created_at DESC, id DESC
		LIMIT $5
	`, orderID, entryType, cursorTime, cursorID, limit+1)
	if err != nil {
		return nil, false, fmt.Errorf("list ledger entries cursor error: %w", err)
	}
	defer rows.Close()

	items := make([]LedgerEntryItem, 0)
	for rows.Next() {
		var it LedgerEntryItem
		if scanErr := rows.Scan(&it.ID, &it.PaymentID, &it.OrderID, &it.EntryType, &it.Amount, &it.BalanceAfter, &it.ReasonCode, &it.Description, &it.CreatedAt); scanErr != nil {
			return nil, false, scanErr
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	hasMore := len(items) > limit
	if hasMore {
		items = items[:limit]
	}
	return items, hasMore, nil
}

func (r *Repository) ProcessManualRefundTx(ctx context.Context, orderID, reason string) (*ProcessRefundResponse, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin manual refund tx error: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var paymentID uuid.UUID
	var bookingID, consultationID *uuid.UUID
	var grossAmount decimal.Decimal
	var txStatus string
	err = tx.QueryRow(ctx, `
		SELECT id, booking_id, consultation_id, gross_amount, transaction_status::text
		FROM payments
		WHERE order_id = $1
		FOR UPDATE
	`, orderID).Scan(&paymentID, &bookingID, &consultationID, &grossAmount, &txStatus)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrRefundNotFound
		}
		return nil, fmt.Errorf("lock payment for refund error: %w", err)
	}
	if txStatus != "SETTLEMENT" && txStatus != "CAPTURE" {
		return nil, ErrRefundNotEligible
	}

	if err := transitionRefundTargetTx(ctx, tx, bookingID, consultationID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE payments SET transaction_status = 'REFUND', updated_at = CURRENT_TIMESTAMP WHERE id = $1`, paymentID); err != nil {
		return nil, fmt.Errorf("update payment refund status error: %w", err)
	}
	if err := insertRefundDebitLedgerTx(ctx, tx, paymentID, orderID, grossAmount, reason); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit manual refund tx error: %w", err)
	}

	return &ProcessRefundResponse{
		OrderID:        orderID,
		RefundStatus:   "REFUNDED",
		RefundedAmount: grossAmount,
		ProcessedAt:    time.Now().UTC(),
	}, nil
}

func transitionRefundTargetTx(ctx context.Context, tx pgx.Tx, bookingID, consultationID *uuid.UUID) error {
	if bookingID != nil {
		var status string
		if err := tx.QueryRow(ctx, `SELECT status::text FROM home_care_bookings WHERE id = $1 FOR UPDATE`, *bookingID).Scan(&status); err != nil {
			return ErrRefundNotEligible
		}
		if status != "REQUIRES_REFUND" {
			return ErrRefundNotEligible
		}
		_, err := tx.Exec(ctx, `UPDATE home_care_bookings SET status = 'REFUNDED', updated_at = CURRENT_TIMESTAMP WHERE id = $1`, *bookingID)
		return err
	}
	if consultationID != nil {
		var status string
		if err := tx.QueryRow(ctx, `SELECT status::text FROM consultations WHERE id = $1 FOR UPDATE`, *consultationID).Scan(&status); err != nil {
			return ErrRefundNotEligible
		}
		if status != "REQUIRES_REFUND" {
			return ErrRefundNotEligible
		}
		_, err := tx.Exec(ctx, `UPDATE consultations SET status = 'REFUNDED', updated_at = CURRENT_TIMESTAMP WHERE id = $1`, *consultationID)
		return err
	}
	return ErrRefundNotEligible
}

func insertRefundDebitLedgerTx(ctx context.Context, tx pgx.Tx, paymentID uuid.UUID, orderID string, amount decimal.Decimal, reason string) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, ledgerLockID); err != nil {
		return err
	}
	var prevBalance decimal.Decimal
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE((SELECT balance_after FROM financial_ledger_entries ORDER BY created_at DESC, id DESC LIMIT 1), 0)
	`).Scan(&prevBalance); err != nil {
		return fmt.Errorf("query latest global ledger balance error: %w", err)
	}

	newBalance := prevBalance.Sub(amount)
	_, err := tx.Exec(ctx, `
		INSERT INTO financial_ledger_entries (payment_id, order_id, entry_type, amount, balance_after, reason_code, description)
		VALUES ($1, $2, 'DEBIT', $3, $4, 'MANUAL_ADMIN_REFUND', $5)
	`, paymentID, orderID, amount, newBalance, reason)
	return err
}

func (r *Repository) GetOperationalMetrics(ctx context.Context) (*OperationalMetrics, error) {
	var m OperationalMetrics
	var refundBookings, refundConsultations int64
	err := r.pool.QueryRow(ctx, `
		SELECT
			(SELECT COUNT(*) FROM home_care_bookings WHERE status IN ('CONFIRMED', 'IN_TRANSIT', 'IN_SERVICE')),
			(SELECT COUNT(*) FROM consultations WHERE status IN ('PAID_WAITING_DOCTOR', 'ACTIVE')),
			(SELECT COUNT(*) FROM ambulance_requests WHERE status IN ('SEARCHING_FLEET', 'FLEET_ASSIGNED', 'EN_ROUTE_PICKUP', 'ON_SCENE', 'EN_ROUTE_HOSPITAL')),
			(SELECT COUNT(*) FROM healthcare_providers WHERE verification_status = 'PENDING'),
			(SELECT COUNT(*) FROM home_care_bookings WHERE status = 'REQUIRES_REFUND'),
			(SELECT COUNT(*) FROM consultations WHERE status = 'REQUIRES_REFUND'),
			(SELECT COUNT(*) FROM ambulance_fleets WHERE is_active = TRUE AND operational_status = 'AVAILABLE'),
			(SELECT COUNT(*) FROM ambulance_fleets WHERE is_active = TRUE AND operational_status IN ('ASSIGNED', 'DISPATCHED')),
			(SELECT COALESCE(SUM(CASE WHEN entry_type = 'CREDIT' THEN amount ELSE -amount END), 0) FROM financial_ledger_entries)
	`).Scan(
		&m.ActiveBookings,
		&m.ActiveConsultations,
		&m.ActiveAmbulanceRequests,
		&m.PendingProviderVerification,
		&refundBookings,
		&refundConsultations,
		&m.AvailableFleets,
		&m.DispatchedFleets,
		&m.LedgerBalance,
	)
	if err != nil {
		return nil, fmt.Errorf("get operational metrics error: %w", err)
	}
	m.RequiresRefundCount = refundBookings + refundConsultations
	return &m, nil
}
