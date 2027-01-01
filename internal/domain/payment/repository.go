package payment

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/bridge-care/backend/internal/platform/events"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

var ErrPaymentNotFound = errors.New("payment record not found")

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

func (r *Repository) LockPaymentByOrderIDTx(ctx context.Context, tx pgx.Tx, orderID string) (*Payment, error) {
	query := `
		SELECT id, order_id, booking_id, consultation_id, ambulance_request_id,
		       gross_amount, currency, payment_type, transaction_status::text,
		       payment_token, redirect_url, settlement_time, expiry_time, created_at, updated_at, patient_id
		FROM payments
		WHERE order_id = $1
		FOR UPDATE
	`
	var p Payment
	err := tx.QueryRow(ctx, query, orderID).Scan(
		&p.ID, &p.OrderID, &p.BookingID, &p.ConsultationID, &p.AmbulanceRequestID,
		&p.GrossAmount, &p.Currency, &p.PaymentType, &p.TransactionStatus,
		&p.PaymentToken, &p.RedirectURL, &p.SettlementTime, &p.ExpiryTime, &p.CreatedAt, &p.UpdatedAt, &p.ownerID,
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
		    settlement_announced_at = CASE WHEN $3 IS NOT NULL THEN clock_timestamp() ELSE settlement_announced_at END,
		    settlement_retry_count = CASE WHEN $3 IS NOT NULL THEN 0 ELSE settlement_retry_count END,
		    updated_at = CURRENT_TIMESTAMP
		WHERE order_id = $4
	`
	if _, err := tx.Exec(ctx, query, status, paymentType, settlementTime, orderID); err != nil {
		return fmt.Errorf("update payment status error: %w", err)
	}
	return nil
}

func (r *Repository) AppendChainedLedgerTx(ctx context.Context, tx pgx.Tx, paymentID *uuid.UUID, orderID string, entryType string, amount decimal.Decimal, reasonCode string, desc string) error {
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", ledgerLockID); err != nil {
		return fmt.Errorf("acquire ledger lock error: %w", err)
	}
	prevBalance, createdAt, err := latestLedger(ctx, tx)
	if err != nil {
		return fmt.Errorf("query latest ledger balance error: %w", err)
	}

	nextBalance := prevBalance.Add(amount)
	if entryType == "DEBIT" {
		nextBalance = prevBalance.Sub(amount)
	}
	insertSQL := `
		INSERT INTO financial_ledger_entries (id, payment_id, order_id, entry_type, amount, balance_after, reason_code, description, created_at)
		VALUES ($1, $2, $3, $4::ledger_entry_type_enum, $5, $6, $7, $8, $9)
	`
	if _, err := tx.Exec(ctx, insertSQL, uuid.New(), paymentID, orderID, entryType, amount, nextBalance, reasonCode, desc, createdAt); err != nil {
		return fmt.Errorf("append ledger entry error: %w", err)
	}
	return appendLedgerPosted(ctx, tx, nextBalance)
}

func (r *Repository) GetPaymentWithOwnerByOrderID(ctx context.Context, orderID string) (*PaymentOwnerInfo, error) {
	query := `
		SELECT p.id, p.order_id, p.booking_id, p.consultation_id, p.ambulance_request_id,
		       p.gross_amount, p.currency, p.payment_type, p.transaction_status::text,
		       CASE WHEN p.transaction_status = 'PENDING' THEN p.payment_token END,
		       CASE WHEN p.transaction_status = 'PENDING' THEN p.redirect_url END,
		       p.settlement_time, p.expiry_time, p.created_at, p.updated_at,
		       COALESCE(p.patient_id, o.patient_id),
		       CASE
		           WHEN p.booking_id IS NOT NULL THEN 'BOOKING'
		           WHEN p.consultation_id IS NOT NULL THEN 'CONSULTATION'
		           ELSE 'AMBULANCE'
		       END,
		       COALESCE(o.status, 'PENDING_PAYMENT')
		FROM payments p
		LEFT JOIN payment_orders o ON o.order_ref = COALESCE(p.booking_id, p.consultation_id, p.ambulance_request_id)
		 AND o.order_type = CASE WHEN p.booking_id IS NOT NULL THEN 'BOOKING' WHEN p.consultation_id IS NOT NULL THEN 'CONSULTATION' ELSE 'AMBULANCE' END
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
		LEFT JOIN payment_orders o ON o.order_ref = COALESCE(p.booking_id, p.consultation_id, p.ambulance_request_id)
		 AND o.order_type = CASE WHEN p.booking_id IS NOT NULL THEN 'BOOKING' WHEN p.consultation_id IS NOT NULL THEN 'CONSULTATION' ELSE 'AMBULANCE' END
		WHERE ($1::uuid IS NULL OR COALESCE(p.patient_id, o.patient_id) = $1)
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
		       CASE WHEN p.transaction_status = 'PENDING' THEN p.payment_token END,
		       CASE WHEN p.transaction_status = 'PENDING' THEN p.redirect_url END,
		       p.settlement_time, p.expiry_time, p.created_at, p.updated_at,
		       COALESCE(p.patient_id, o.patient_id),
		       CASE
		           WHEN p.booking_id IS NOT NULL THEN 'BOOKING'
		           WHEN p.consultation_id IS NOT NULL THEN 'CONSULTATION'
		           ELSE 'AMBULANCE'
		       END,
		       COALESCE(o.status, 'PENDING_PAYMENT')
		FROM payments p
		LEFT JOIN payment_orders o ON o.order_ref = COALESCE(p.booking_id, p.consultation_id, p.ambulance_request_id)
		 AND o.order_type = CASE WHEN p.booking_id IS NOT NULL THEN 'BOOKING' WHEN p.consultation_id IS NOT NULL THEN 'CONSULTATION' ELSE 'AMBULANCE' END
		WHERE ($1::uuid IS NULL OR COALESCE(p.patient_id, o.patient_id) = $1)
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

func latestLedger(ctx context.Context, tx pgx.Tx) (decimal.Decimal, time.Time, error) {
	var balance decimal.Decimal
	var at time.Time
	err := tx.QueryRow(ctx, `SELECT COALESCE(e.balance_after, b.balance_after, 0),
		        GREATEST(clock_timestamp(), COALESCE(e.created_at, b.created_at) + INTERVAL '1 microsecond')
		 FROM (VALUES (TRUE)) AS base(singleton)
		 LEFT JOIN ledger_opening_balance b USING (singleton)
		 LEFT JOIN LATERAL (
		     SELECT balance_after, created_at FROM financial_ledger_entries
		     WHERE created_at > COALESCE(b.created_at, '-infinity'::timestamptz)
		     ORDER BY created_at DESC, id DESC LIMIT 1
		 ) e ON TRUE`).Scan(&balance, &at)
	return balance, at, err
}

func appendLedgerPosted(ctx context.Context, tx pgx.Tx, balance decimal.Decimal) error {
	return events.Append(ctx, tx, "payment", "ledger_posted", "ledger", struct {
		Balance decimal.Decimal `json:"balance_after"`
	}{balance})
}

func RepublishLedger(ctx context.Context, pool *pgxpool.Pool) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", ledgerLockID); err != nil {
			return err
		}
		balance, _, err := latestLedger(ctx, tx)
		if err != nil {
			return err
		}
		return appendLedgerPosted(ctx, tx, balance)
	})
}
