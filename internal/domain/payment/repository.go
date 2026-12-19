package payment

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

var (
	ErrPaymentNotFound     = errors.New("payment record not found")
	ErrSlotOverlapConflict = errors.New("exclusion constraint violation on slot confirmation")
)

const ledgerLockID int64 = 99112233

type Repository struct {
	pool *pgxpool.Pool
}

func NewRepository(pool *pgxpool.Pool) *Repository {
	return &Repository{pool: pool}
}

func (r *Repository) BeginTx(ctx context.Context) (pgx.Tx, error) {
	return r.pool.Begin(ctx)
}

func (r *Repository) CreatePayment(ctx context.Context, p *Payment) error {
	query := `
		INSERT INTO payments (
			id, order_id, booking_id, consultation_id, ambulance_request_id,
			gross_amount, currency, payment_type, transaction_status,
			payment_token, redirect_url, settlement_time, expiry_time, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::payment_gateway_status_enum, $10, $11, $12, $13, $14, $15)
	`
	_, err := r.pool.Exec(
		ctx, query,
		p.ID, p.OrderID, p.BookingID, p.ConsultationID, p.AmbulanceRequestID,
		p.GrossAmount, p.Currency, p.PaymentType, p.TransactionStatus,
		p.PaymentToken, p.RedirectURL, p.SettlementTime, p.ExpiryTime, p.CreatedAt, p.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("create payment error: %w", err)
	}
	return nil
}

func (r *Repository) LockPaymentByOrderIDTx(ctx context.Context, tx pgx.Tx, orderID string) (*Payment, error) {
	query := `
		SELECT id, order_id, booking_id, consultation_id, ambulance_request_id,
		       gross_amount, currency, payment_type, transaction_status::text,
		       payment_token, redirect_url, settlement_time, expiry_time, created_at, updated_at
		FROM payments
		WHERE order_id = $1
		FOR UPDATE
	`
	var p Payment
	err := tx.QueryRow(ctx, query, orderID).Scan(
		&p.ID, &p.OrderID, &p.BookingID, &p.ConsultationID, &p.AmbulanceRequestID,
		&p.GrossAmount, &p.Currency, &p.PaymentType, &p.TransactionStatus,
		&p.PaymentToken, &p.RedirectURL, &p.SettlementTime, &p.ExpiryTime, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrPaymentNotFound
		}
		return nil, fmt.Errorf("lock payment error: %w", err)
	}
	return &p, nil
}

func (r *Repository) InsertWebhookEventIfNewTx(ctx context.Context, tx pgx.Tx, orderID string, status string, payloadHash string, rawPayload []byte) (bool, error) {
	query := `
		INSERT INTO payment_webhook_events (id, order_id, transaction_status, payload_hash, raw_payload, processed_at)
		VALUES ($1, $2, $3, $4, $5, CURRENT_TIMESTAMP)
		ON CONFLICT (order_id, transaction_status) DO NOTHING
	`
	tag, err := tx.Exec(ctx, query, uuid.New(), orderID, status, payloadHash, rawPayload)
	if err != nil {
		return false, fmt.Errorf("record webhook event error: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

func (r *Repository) UpdatePaymentStatusTx(ctx context.Context, tx pgx.Tx, orderID string, status string, paymentType string, settlementTime *time.Time) error {
	query := `
		UPDATE payments
		SET transaction_status = $1::payment_gateway_status_enum,
		    payment_type = NULLIF($2, ''),
		    settlement_time = COALESCE($3, settlement_time),
		    updated_at = CURRENT_TIMESTAMP
		WHERE order_id = $4
	`
	if _, err := tx.Exec(ctx, query, status, paymentType, settlementTime, orderID); err != nil {
		return fmt.Errorf("update payment status error: %w", err)
	}
	return nil
}

func (r *Repository) ConfirmTargetPendingTx(ctx context.Context, tx pgx.Tx, p *Payment) (bool, error) {
	sp, err := tx.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin target savepoint error: %w", err)
	}

	tag, execErr := execPendingConfirmTx(ctx, sp, p)
	if execErr != nil {
		_ = sp.Rollback(ctx)
		var pgErr *pgconn.PgError
		if errors.As(execErr, &pgErr) && pgErr.Code == "23P01" {
			return false, ErrSlotOverlapConflict
		}
		return false, fmt.Errorf("confirm pending target error: %w", execErr)
	}
	if err := sp.Commit(ctx); err != nil {
		return false, fmt.Errorf("commit target savepoint error: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

func execPendingConfirmTx(ctx context.Context, tx pgx.Tx, p *Payment) (pgconn.CommandTag, error) {
	switch {
	case p.BookingID != nil:
		return tx.Exec(ctx, "UPDATE home_care_bookings SET status = 'CONFIRMED', updated_at = CURRENT_TIMESTAMP WHERE id = $1 AND status = 'PENDING_PAYMENT'", *p.BookingID)
	case p.ConsultationID != nil:
		return tx.Exec(ctx, "UPDATE consultations SET status = 'PAID_WAITING_DOCTOR', updated_at = CURRENT_TIMESTAMP WHERE id = $1 AND status = 'PENDING_PAYMENT'", *p.ConsultationID)
	case p.AmbulanceRequestID != nil:
		return tx.Exec(ctx, "UPDATE ambulance_requests SET status = 'COMPLETED', updated_at = CURRENT_TIMESTAMP WHERE id = $1 AND status = 'ARRIVED_HOSPITAL'", *p.AmbulanceRequestID)
	default:
		return pgconn.CommandTag{}, nil
	}
}

func (r *Repository) GetTargetAuthoritativeAmountTx(ctx context.Context, tx pgx.Tx, p *Payment) (decimal.Decimal, error) {
	var query string
	var targetID uuid.UUID
	switch {
	case p.BookingID != nil:
		query = "SELECT total_price FROM home_care_bookings WHERE id = $1 FOR UPDATE"
		targetID = *p.BookingID
	case p.ConsultationID != nil:
		query = "SELECT price FROM consultations WHERE id = $1 FOR UPDATE"
		targetID = *p.ConsultationID
	case p.AmbulanceRequestID != nil:
		query = "SELECT total_fare FROM ambulance_requests WHERE id = $1 FOR UPDATE"
		targetID = *p.AmbulanceRequestID
	default:
		return decimal.Zero, ErrValidation
	}
	var amount decimal.Decimal
	if err := tx.QueryRow(ctx, query, targetID).Scan(&amount); err != nil {
		return decimal.Zero, fmt.Errorf("query authoritative target amount error: %w", err)
	}
	return amount, nil
}

func (r *Repository) MarkTargetRequiresRefundTx(ctx context.Context, tx pgx.Tx, p *Payment) error {
	var err error
	switch {
	case p.BookingID != nil:
		_, err = tx.Exec(ctx, "UPDATE home_care_bookings SET status = 'REQUIRES_REFUND', updated_at = CURRENT_TIMESTAMP WHERE id = $1 AND status IN ('PENDING_PAYMENT', 'EXPIRED', 'CANCELLED')", *p.BookingID)
	case p.ConsultationID != nil:
		_, err = tx.Exec(ctx, "UPDATE consultations SET status = 'REQUIRES_REFUND', updated_at = CURRENT_TIMESTAMP WHERE id = $1 AND status IN ('PENDING_PAYMENT', 'EXPIRED', 'CANCELLED')", *p.ConsultationID)
	case p.AmbulanceRequestID != nil:
		_, err = tx.Exec(ctx, "UPDATE ambulance_requests SET status = 'CANCELLED', updated_at = CURRENT_TIMESTAMP WHERE id = $1 AND status IN ('SEARCHING_FLEET', 'ARRIVED_HOSPITAL')", *p.AmbulanceRequestID)
	}
	if err != nil {
		return fmt.Errorf("mark target requires refund error: %w", err)
	}
	return nil
}

func (r *Repository) CancelOrExpireTargetPendingTx(ctx context.Context, tx pgx.Tx, p *Payment, nextStatus string) error {
	var err error
	switch {
	case p.BookingID != nil:
		_, err = tx.Exec(ctx, "UPDATE home_care_bookings SET status = $1::booking_status_enum, updated_at = CURRENT_TIMESTAMP WHERE id = $2 AND status = 'PENDING_PAYMENT'", nextStatus, *p.BookingID)
	case p.ConsultationID != nil:
		_, err = tx.Exec(ctx, "UPDATE consultations SET status = $1::consultation_status_enum, updated_at = CURRENT_TIMESTAMP WHERE id = $2 AND status = 'PENDING_PAYMENT'", nextStatus, *p.ConsultationID)
	case p.AmbulanceRequestID != nil:
		_, err = tx.Exec(ctx, "UPDATE ambulance_requests SET status = 'CANCELLED', updated_at = CURRENT_TIMESTAMP WHERE id = $1 AND status = 'SEARCHING_FLEET'", *p.AmbulanceRequestID)
	}
	if err != nil {
		return fmt.Errorf("cancel/expire pending target error: %w", err)
	}
	return nil
}

func (r *Repository) AppendChainedLedgerTx(ctx context.Context, tx pgx.Tx, paymentID *uuid.UUID, orderID string, entryType string, amount decimal.Decimal, reasonCode string, desc string) error {
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", ledgerLockID); err != nil {
		return fmt.Errorf("acquire ledger lock error: %w", err)
	}
	var prevBalance decimal.Decimal
	if err := tx.QueryRow(
		ctx,
		"SELECT COALESCE((SELECT balance_after FROM financial_ledger_entries ORDER BY created_at DESC, id DESC LIMIT 1), 0)",
	).Scan(&prevBalance); err != nil {
		return fmt.Errorf("query latest ledger balance error: %w", err)
	}

	nextBalance := prevBalance.Add(amount)
	if entryType == "DEBIT" {
		nextBalance = prevBalance.Sub(amount)
	}
	insertSQL := `
		INSERT INTO financial_ledger_entries (id, payment_id, order_id, entry_type, amount, balance_after, reason_code, description, created_at)
		VALUES ($1, $2, $3, $4::ledger_entry_type_enum, $5, $6, $7, $8, CURRENT_TIMESTAMP)
	`
	if _, err := tx.Exec(ctx, insertSQL, uuid.New(), paymentID, orderID, entryType, amount, nextBalance, reasonCode, desc); err != nil {
		return fmt.Errorf("append ledger entry error: %w", err)
	}
	return nil
}

func (r *Repository) GetBookingSlotPeriodTx(ctx context.Context, tx pgx.Tx, bookingID uuid.UUID) (uuid.UUID, time.Time, time.Time, error) {
	query := `SELECT healthcare_provider_id, lower(booking_period), upper(booking_period) FROM home_care_bookings WHERE id = $1`
	var providerID uuid.UUID
	var start, end time.Time
	if err := tx.QueryRow(ctx, query, bookingID).Scan(&providerID, &start, &end); err != nil {
		return uuid.Nil, time.Time{}, time.Time{}, fmt.Errorf("get booking slot period error: %w", err)
	}
	return providerID, start, end, nil
}

func (r *Repository) GetPaymentWithOwnerByOrderID(ctx context.Context, orderID string) (*PaymentOwnerInfo, error) {
	query := `
		SELECT p.id, p.order_id, p.booking_id, p.consultation_id, p.ambulance_request_id,
		       p.gross_amount, p.currency, p.payment_type, p.transaction_status::text,
		       p.payment_token, p.redirect_url, p.settlement_time, p.expiry_time, p.created_at, p.updated_at,
		       COALESCE(b.patient_id, c.patient_id, a.patient_id),
		       CASE
		           WHEN p.booking_id IS NOT NULL THEN 'BOOKING'
		           WHEN p.consultation_id IS NOT NULL THEN 'CONSULTATION'
		           ELSE 'AMBULANCE'
		       END,
		       COALESCE(b.status::text, c.status::text, a.status::text)
		FROM payments p
		LEFT JOIN home_care_bookings b ON b.id = p.booking_id
		LEFT JOIN consultations c ON c.id = p.consultation_id
		LEFT JOIN ambulance_requests a ON a.id = p.ambulance_request_id
		WHERE p.order_id = $1
	`
	row := r.pool.QueryRow(ctx, query, orderID)
	info, err := scanPaymentOwnerInfo(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrPaymentNotFound
		}
		return nil, fmt.Errorf("get payment with owner error: %w", err)
	}
	return info, nil
}

func (r *Repository) countPayments(ctx context.Context, f PaymentListFilter) (int, error) {
	countQuery := `
		SELECT COUNT(*)
		FROM payments p
		LEFT JOIN home_care_bookings b ON b.id = p.booking_id
		LEFT JOIN consultations c ON c.id = p.consultation_id
		LEFT JOIN ambulance_requests a ON a.id = p.ambulance_request_id
		WHERE ($1::uuid IS NULL OR COALESCE(b.patient_id, c.patient_id, a.patient_id) = $1)
		  AND ($2 = '' OR p.transaction_status::text = $2)
		  AND ($3 = '' OR CASE
		      WHEN p.booking_id IS NOT NULL THEN 'BOOKING'
		      WHEN p.consultation_id IS NOT NULL THEN 'CONSULTATION'
		      ELSE 'AMBULANCE'
		  END = $3)
	`
	var total int
	if err := r.pool.QueryRow(ctx, countQuery, f.PatientID, f.Status, f.ServiceType).Scan(&total); err != nil {
		return 0, fmt.Errorf("count payments error: %w", err)
	}
	return total, nil
}

func (r *Repository) ListPayments(ctx context.Context, f PaymentListFilter) ([]PaymentOwnerInfo, int, error) {
	total, err := r.countPayments(ctx, f)
	if err != nil {
		return nil, 0, err
	}

	query := `
		SELECT p.id, p.order_id, p.booking_id, p.consultation_id, p.ambulance_request_id,
		       p.gross_amount, p.currency, p.payment_type, p.transaction_status::text,
		       p.payment_token, p.redirect_url, p.settlement_time, p.expiry_time, p.created_at, p.updated_at,
		       COALESCE(b.patient_id, c.patient_id, a.patient_id),
		       CASE
		           WHEN p.booking_id IS NOT NULL THEN 'BOOKING'
		           WHEN p.consultation_id IS NOT NULL THEN 'CONSULTATION'
		           ELSE 'AMBULANCE'
		       END,
		       COALESCE(b.status::text, c.status::text, a.status::text)
		FROM payments p
		LEFT JOIN home_care_bookings b ON b.id = p.booking_id
		LEFT JOIN consultations c ON c.id = p.consultation_id
		LEFT JOIN ambulance_requests a ON a.id = p.ambulance_request_id
		WHERE ($1::uuid IS NULL OR COALESCE(b.patient_id, c.patient_id, a.patient_id) = $1)
		  AND ($2 = '' OR p.transaction_status::text = $2)
		  AND ($3 = '' OR CASE
		      WHEN p.booking_id IS NOT NULL THEN 'BOOKING'
		      WHEN p.consultation_id IS NOT NULL THEN 'CONSULTATION'
		      ELSE 'AMBULANCE'
		  END = $3)
		ORDER BY p.created_at DESC
		LIMIT $4 OFFSET $5
	`
	rows, err := r.pool.Query(ctx, query, f.PatientID, f.Status, f.ServiceType, f.Limit, (f.Page-1)*f.Limit)
	if err != nil {
		return nil, 0, fmt.Errorf("list payments error: %w", err)
	}
	defer rows.Close()

	list := make([]PaymentOwnerInfo, 0)
	for rows.Next() {
		item, scanErr := scanPaymentOwnerInfo(rows)
		if scanErr != nil {
			return nil, 0, scanErr
		}
		list = append(list, *item)
	}
	return list, total, rows.Err()
}

func scanPaymentOwnerInfo(row pgx.Row) (*PaymentOwnerInfo, error) {
	var item PaymentOwnerInfo
	err := row.Scan(
		&item.ID, &item.OrderID, &item.BookingID, &item.ConsultationID, &item.AmbulanceRequestID,
		&item.GrossAmount, &item.Currency, &item.PaymentType, &item.TransactionStatus,
		&item.PaymentToken, &item.RedirectURL, &item.SettlementTime, &item.ExpiryTime,
		&item.CreatedAt, &item.UpdatedAt, &item.PatientID, &item.ServiceType, &item.TargetStatus,
	)
	if err != nil {
		return nil, err
	}
	return &item, nil
}
