package payment

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

var (
	ErrPaymentNotFound = errors.New("payment record not found")
)

type Repository interface {
	CreatePayment(ctx context.Context, p *Payment) error
	GetPaymentByOrderID(ctx context.Context, orderID string) (*Payment, error)
	UpdatePaymentStatus(ctx context.Context, orderID string, status string, paymentType string, settlementTime *time.Time) error
	IsWebhookProcessed(ctx context.Context, orderID string, status string) (bool, error)
	RecordWebhookEvent(ctx context.Context, orderID string, status string, payloadHash string, rawPayload []byte) error
	RecordLedgerEntry(ctx context.Context, paymentID *uuid.UUID, orderID string, entryType string, amount decimal.Decimal, balanceAfter decimal.Decimal, reasonCode string, desc string) error
	ConfirmTargetEntity(ctx context.Context, p *Payment) error
	MarkTargetRequiresRefund(ctx context.Context, p *Payment) error
	GetBookingSlotInfo(ctx context.Context, bookingID uuid.UUID) (uuid.UUID, time.Time, error)
}

type postgresRepository struct {
	pool *pgxpool.Pool
}

func NewRepository(pool *pgxpool.Pool) Repository {
	return &postgresRepository{pool: pool}
}

func (r *postgresRepository) CreatePayment(ctx context.Context, p *Payment) error {
	query := `
		INSERT INTO payments (
			id, order_id, booking_id, consultation_id, ambulance_request_id,
			gross_amount, currency, payment_type, transaction_status,
			payment_token, redirect_url, settlement_time, expiry_time,
			created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5,
			$6, $7, $8, $9,
			$10, $11, $12, $13,
			$14, $15
		)
	`
	_, err := r.pool.Exec(ctx, query,
		p.ID,
		p.OrderID,
		p.BookingID,
		p.ConsultationID,
		p.AmbulanceRequestID,
		p.GrossAmount,
		p.Currency,
		p.PaymentType,
		p.TransactionStatus,
		p.PaymentToken,
		p.RedirectURL,
		p.SettlementTime,
		p.ExpiryTime,
		p.CreatedAt,
		p.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("create payment error: %w", err)
	}
	return nil
}

func (r *postgresRepository) GetPaymentByOrderID(ctx context.Context, orderID string) (*Payment, error) {
	query := `
		SELECT id, order_id, booking_id, consultation_id, ambulance_request_id,
		       gross_amount, currency, payment_type, transaction_status,
		       payment_token, redirect_url, settlement_time, expiry_time,
		       created_at, updated_at
		FROM payments
		WHERE order_id = $1
	`
	row := r.pool.QueryRow(ctx, query, orderID)
	var p Payment
	err := row.Scan(
		&p.ID,
		&p.OrderID,
		&p.BookingID,
		&p.ConsultationID,
		&p.AmbulanceRequestID,
		&p.GrossAmount,
		&p.Currency,
		&p.PaymentType,
		&p.TransactionStatus,
		&p.PaymentToken,
		&p.RedirectURL,
		&p.SettlementTime,
		&p.ExpiryTime,
		&p.CreatedAt,
		&p.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrPaymentNotFound
		}
		return nil, fmt.Errorf("get payment by order id error: %w", err)
	}
	return &p, nil
}

func (r *postgresRepository) UpdatePaymentStatus(ctx context.Context, orderID string, status string, paymentType string, settlementTime *time.Time) error {
	query := `
		UPDATE payments
		SET transaction_status = $1, payment_type = $2, settlement_time = $3, updated_at = CURRENT_TIMESTAMP
		WHERE order_id = $4
	`
	_, err := r.pool.Exec(ctx, query, status, paymentType, settlementTime, orderID)
	if err != nil {
		return fmt.Errorf("update payment status error: %w", err)
	}
	return nil
}

func (r *postgresRepository) IsWebhookProcessed(ctx context.Context, orderID string, status string) (bool, error) {
	query := `
		SELECT 1 FROM payment_webhook_events
		WHERE order_id = $1 AND transaction_status = $2
	`
	var dummy int
	err := r.pool.QueryRow(ctx, query, orderID, status).Scan(&dummy)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, fmt.Errorf("check webhook idempotency error: %w", err)
	}
	return true, nil
}

func (r *postgresRepository) RecordWebhookEvent(ctx context.Context, orderID string, status string, payloadHash string, rawPayload []byte) error {
	query := `
		INSERT INTO payment_webhook_events (id, order_id, transaction_status, payload_hash, raw_payload, processed_at)
		VALUES ($1, $2, $3, $4, $5, CURRENT_TIMESTAMP)
		ON CONFLICT (order_id, transaction_status) DO NOTHING
	`
	_, err := r.pool.Exec(ctx, query, uuid.New(), orderID, status, payloadHash, rawPayload)
	if err != nil {
		return fmt.Errorf("record webhook event error: %w", err)
	}
	return nil
}

func (r *postgresRepository) RecordLedgerEntry(ctx context.Context, paymentID *uuid.UUID, orderID string, entryType string, amount decimal.Decimal, balanceAfter decimal.Decimal, reasonCode string, desc string) error {
	query := `
		INSERT INTO financial_ledger_entries (id, payment_id, order_id, entry_type, amount, balance_after, reason_code, description, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, CURRENT_TIMESTAMP)
	`
	_, err := r.pool.Exec(ctx, query, uuid.New(), paymentID, orderID, entryType, amount, balanceAfter, reasonCode, desc)
	if err != nil {
		return fmt.Errorf("record ledger entry error: %w", err)
	}
	return nil
}

func (r *postgresRepository) ConfirmTargetEntity(ctx context.Context, p *Payment) error {
	if p.BookingID != nil {
		query := `UPDATE home_care_bookings SET status = 'CONFIRMED', updated_at = CURRENT_TIMESTAMP WHERE id = $1`
		if _, err := r.pool.Exec(ctx, query, *p.BookingID); err != nil {
			return fmt.Errorf("confirm booking error: %w", err)
		}
	} else if p.ConsultationID != nil {
		query := `UPDATE consultations SET status = 'PAID_WAITING_DOCTOR', updated_at = CURRENT_TIMESTAMP WHERE id = $1`
		if _, err := r.pool.Exec(ctx, query, *p.ConsultationID); err != nil {
			return fmt.Errorf("confirm consultation error: %w", err)
		}
	} else if p.AmbulanceRequestID != nil {
		query := `UPDATE ambulance_requests SET status = 'FLEET_ASSIGNED', updated_at = CURRENT_TIMESTAMP WHERE id = $1`
		if _, err := r.pool.Exec(ctx, query, *p.AmbulanceRequestID); err != nil {
			return fmt.Errorf("confirm ambulance request error: %w", err)
		}
	}
	return nil
}

func (r *postgresRepository) MarkTargetRequiresRefund(ctx context.Context, p *Payment) error {
	if p.BookingID != nil {
		query := `UPDATE home_care_bookings SET status = 'REQUIRES_REFUND', updated_at = CURRENT_TIMESTAMP WHERE id = $1`
		if _, err := r.pool.Exec(ctx, query, *p.BookingID); err != nil {
			return fmt.Errorf("mark booking requires refund error: %w", err)
		}
	} else if p.ConsultationID != nil {
		query := `UPDATE consultations SET status = 'CANCELLED', updated_at = CURRENT_TIMESTAMP WHERE id = $1`
		if _, err := r.pool.Exec(ctx, query, *p.ConsultationID); err != nil {
			return fmt.Errorf("mark consultation cancelled error: %w", err)
		}
	} else if p.AmbulanceRequestID != nil {
		query := `UPDATE ambulance_requests SET status = 'CANCELLED', updated_at = CURRENT_TIMESTAMP WHERE id = $1`
		if _, err := r.pool.Exec(ctx, query, *p.AmbulanceRequestID); err != nil {
			return fmt.Errorf("mark ambulance request cancelled error: %w", err)
		}
	}
	return nil
}

func (r *postgresRepository) GetBookingSlotInfo(ctx context.Context, bookingID uuid.UUID) (uuid.UUID, time.Time, error) {
	query := `SELECT healthcare_provider_id, lower(booking_period) FROM home_care_bookings WHERE id = $1`
	var providerID uuid.UUID
	var startTime time.Time
	err := r.pool.QueryRow(ctx, query, bookingID).Scan(&providerID, &startTime)
	if err != nil {
		return uuid.Nil, time.Time{}, fmt.Errorf("get booking slot info error: %w", err)
	}
	return providerID, startTime, nil
}
