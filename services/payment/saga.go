package payment

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/platform/events"
	"github.com/bridge-care/backend/internal/platform/ordersaga"
)

var ErrRefundNotEligible = errors.New("order is not in REQUIRES_REFUND status")

func Subscriptions() []events.Subscription {
	return []events.Subscription{
		{Consumer: "payment_booking", Source: "booking", Names: []string{ordersaga.OrderChanged}, Handler: projectOrder(ordersaga.BookingType)},
		{Consumer: "payment_consultation", Source: "consultation", Names: []string{ordersaga.OrderChanged}, Handler: projectOrder(ordersaga.ConsultationType)},
		{Consumer: "payment_ambulance", Source: "ambulance", Names: []string{ordersaga.OrderChanged}, Handler: projectOrder(ordersaga.AmbulanceType)},
	}
}

func projectOrder(kind string) events.Handler {
	return func(ctx context.Context, tx pgx.Tx, event events.Event) error {
		var o ordersaga.Order
		if err := event.Decode(&o); err != nil {
			return err
		}
		if o.Type != kind || o.Ref.String() != event.AggregateID || event.Version <= 0 {
			return events.ErrInvalidEvent
		}
		tag, err := tx.Exec(ctx, `
			INSERT INTO payment_orders (order_type, order_ref, patient_id, status, amount, refund_reason, paid_at, version)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			ON CONFLICT (order_type, order_ref) DO UPDATE SET patient_id = EXCLUDED.patient_id, status = EXCLUDED.status,
			amount = EXCLUDED.amount, refund_reason = EXCLUDED.refund_reason, paid_at = EXCLUDED.paid_at, version = EXCLUDED.version, updated_at = CURRENT_TIMESTAMP
			WHERE payment_orders.version < EXCLUDED.version
		`, o.Type, o.Ref, o.PatientID, o.Status, o.Amount, o.RefundReason, o.PaidAt, event.Version)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		if o.Status == "CANCELLED" || o.Status == "EXPIRED" {
			return closePending(ctx, tx, o)
		}
		return nil
	}
}

func closePending(ctx context.Context, tx pgx.Tx, o ordersaga.Order) error {
	status := "CANCEL"
	if o.Status == "EXPIRED" {
		status = "EXPIRE"
	}
	rows, err := tx.Query(ctx, `
		UPDATE payments SET transaction_status = $3::payment_gateway_status_enum
		WHERE CASE $1 WHEN 'BOOKING' THEN booking_id WHEN 'CONSULTATION' THEN consultation_id ELSE ambulance_request_id END = $2
		  AND transaction_status = 'PENDING'
		RETURNING order_id
	`, o.Type, o.Ref, status)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	slices.Sort(ids)
	for _, orderID := range ids {
		target := ordersaga.Target{OrderID: orderID, Type: o.Type, Ref: o.Ref}
		if err := ordersaga.AppendPayment(ctx, tx, orderID, ordersaga.Closed, ordersaga.Closure{Target: target, Reason: o.Status}); err != nil {
			return err
		}
	}
	return nil
}

type RefundReceipt struct {
	OrderID        string          `json:"order_id"`
	RefundStatus   string          `json:"refund_status"`
	RefundedAmount decimal.Decimal `json:"refunded_amount"`
	ProcessedAt    time.Time       `json:"processed_at"`
}

func (s *Service) Refund(ctx context.Context, orderID, reason string) (*RefundReceipt, error) {
	return s.refund(ctx, orderID, reason, audit.Actor{Role: "SYSTEM"})
}

func (s *Service) refund(ctx context.Context, orderID, reason string, actor audit.Actor) (*RefundReceipt, error) {
	var receipt *RefundReceipt
	err := pgx.BeginFunc(ctx, s.repo.pool, func(tx pgx.Tx) error {
		var status string
		projectionErr := tx.QueryRow(ctx, `SELECT o.status FROM payment_orders o JOIN payments p
          ON o.order_ref=COALESCE(p.booking_id,p.consultation_id,p.ambulance_request_id)
          AND o.order_type=CASE WHEN p.booking_id IS NOT NULL THEN 'BOOKING' WHEN p.consultation_id IS NOT NULL THEN 'CONSULTATION' ELSE 'AMBULANCE' END
          WHERE p.order_id=$1 FOR UPDATE OF o`, orderID).Scan(&status)
		if projectionErr != nil && !errors.Is(projectionErr, pgx.ErrNoRows) {
			return projectionErr
		}
		p, err := s.repo.LockPaymentByOrderIDTx(ctx, tx, orderID)
		if err != nil {
			return err
		}
		if status != "REQUIRES_REFUND" || (p.TransactionStatus != "SETTLEMENT" && p.TransactionStatus != "CAPTURE") {
			return ErrRefundNotEligible
		}
		if _, err := tx.Exec(ctx, `UPDATE payments SET transaction_status = 'REFUND' WHERE id = $1`, p.ID); err != nil {
			return err
		}
		now, err := s.recordReversal(ctx, tx, p, "REFUND", "MANUAL_ADMIN_REFUND", reason, actor)
		if err != nil {
			return err
		}
		receipt = &RefundReceipt{OrderID: orderID, RefundStatus: "REFUNDED", RefundedAmount: p.GrossAmount, ProcessedAt: now}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return receipt, nil
}

func (s *Service) recordReversal(ctx context.Context, tx pgx.Tx, p *Payment, status, code, reason string, actor audit.Actor) (time.Time, error) {
	if err := s.repo.AppendChainedLedgerTx(ctx, tx, &p.ID, p.OrderID, "DEBIT", p.GrossAmount, code, reason); err != nil {
		return time.Time{}, err
	}
	now := time.Now().UTC()
	action := "PAYMENT_CHARGEBACK"
	changes := map[string]any{"amount": p.GrossAmount}
	if status == "REFUND" {
		if err := ordersaga.AppendPayment(ctx, tx, p.OrderID, ordersaga.Refunded, ordersaga.Refund{Target: p.target(), Amount: p.GrossAmount, At: now}); err != nil {
			return time.Time{}, err
		}
		action = "REFUND_COMPLETED"
		changes = map[string]any{"refunded_amount": p.GrossAmount}
	}
	return now, audit.Append(ctx, tx, "payment", actor.Entry(action, "PAYMENT", p.OrderID, changes))
}
