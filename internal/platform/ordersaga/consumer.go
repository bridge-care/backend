package ordersaga

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/bridge-care/backend/internal/platform/events"
)

type AfterChange func(context.Context, pgx.Tx, Order) error

func (s Store) Subscription(after AfterChange) events.Subscription {
	return events.Subscription{
		Consumer: s.source + "_payment", Source: PaymentSource, Names: []string{Settled, Closed, Refunded},
		Handler: func(ctx context.Context, tx pgx.Tx, event events.Event) error {
			return s.consume(ctx, tx, event, after)
		},
	}
}

func (s Store) consume(ctx context.Context, tx pgx.Tx, event events.Event, after AfterChange) error {
	var target Target
	if err := event.Decode(&target); err != nil {
		return err
	}
	if target.Type != s.kind {
		return nil
	}
	if target.Ref == uuid.Nil || target.OrderID == "" || target.OrderID != event.AggregateID {
		return events.ErrInvalidEvent
	}
	o, err := s.Read(ctx, tx, target.Ref)
	if err != nil {
		return err
	}
	changed := false
	switch event.Name {
	case Settled:
		changed, err = s.applySettlement(ctx, tx, o, event)
	case Closed:
		var data Closure
		if err := event.Decode(&data); err != nil {
			return err
		}
		if data.Reason != "EXPIRED" && data.Reason != "CANCELLED" {
			return events.ErrInvalidEvent
		}
		if o.Status == "PENDING_PAYMENT" || s.kind == AmbulanceType && o.Status == "SEARCHING_FLEET" {
			if s.kind == AmbulanceType {
				data.Reason = "CANCELLED"
			}
			changed, err = s.persist(ctx, tx, o.Ref, data.Reason, nil, nil)
		}
	case Refunded:
		changed, err = s.applyRefund(ctx, tx, o, event)
	}
	if err != nil || !changed || after == nil {
		return err
	}
	o, err = s.Read(ctx, tx, o.Ref)
	if err != nil {
		return err
	}
	return after(ctx, tx, o)
}

const gatewayRefundReason = "GATEWAY_REFUND"

func (s Store) applyRefund(ctx context.Context, tx pgx.Tx, o Order, event events.Event) (bool, error) {
	var data Refund
	if err := event.Decode(&data); err != nil {
		return false, err
	}
	if data.At.IsZero() || !data.Amount.IsPositive() {
		return false, events.ErrInvalidEvent
	}
	reason := o.RefundReason
	if reason == nil {
		value := gatewayRefundReason
		reason = &value
	}
	if o.Status == "REQUIRES_REFUND" || s.kind != AmbulanceType && o.Status == s.confirmed {
		return s.persist(ctx, tx, o.Ref, "REFUNDED", reason, nil)
	}
	if s.kind != AmbulanceType && o.PaidAt == nil && o.RefundReason == nil {
		switch o.Status {
		case s.pending, "CREATED", "CANCELLED", "EXPIRED":
			_, err := tx.Exec(ctx, "UPDATE "+s.table+" SET refund_reason = $2 WHERE id = $1", o.Ref, reason)
			return false, err
		}
	}
	return false, nil
}

func (s Store) applySettlement(ctx context.Context, tx pgx.Tx, o Order, event events.Event) (bool, error) {
	if o.PaidAt != nil {
		if err := s.closeSettledBilling(ctx, tx, o.Ref, event.AggregateID); err != nil {
			return false, err
		}
		return false, s.appendOrder(ctx, tx, o.Ref, true)
	}
	var data Settlement
	if err := event.Decode(&data); err != nil {
		return false, err
	}
	changed, err := s.settle(ctx, tx, o, data)
	if err == nil {
		err = s.closeSettledBilling(ctx, tx, o.Ref, event.AggregateID)
	}
	return changed, err
}

func (s Store) closeSettledBilling(ctx context.Context, tx pgx.Tx, id uuid.UUID, orderID string) error {
	if s.kind != AmbulanceType {
		return nil
	}
	var newlyIssued bool
	err := tx.QueryRow(ctx, `WITH previous AS (SELECT billing_status FROM ambulance_requests WHERE id = $1)
		UPDATE ambulance_requests a SET billing_status = 'ISSUED', billing_next_attempt_at = NULL
		FROM previous WHERE a.id = $1 AND (previous.billing_status <> 'ISSUED' OR a.billing_next_attempt_at IS NOT NULL)
		RETURNING previous.billing_status <> 'ISSUED'`, id).Scan(&newlyIssued)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil || !newlyIssued {
		return err
	}
	return AuditAmbulanceBilling(ctx, tx, id, orderID)
}

func (s Store) settle(ctx context.Context, tx pgx.Tx, o Order, data Settlement) (bool, error) {
	if data.At.IsZero() || !data.Amount.IsPositive() {
		return false, events.ErrInvalidEvent
	}
	switch o.Status {
	case s.pending, "CREATED", "EXPIRED", "CANCELLED", "SEARCHING_FLEET", "NO_FLEET_AVAILABLE", "REQUIRES_REFUND", "REFUNDED",
		"CONFIRMED", "IN_TRANSIT", "IN_SERVICE", "COMPLETED", "PAID_WAITING_DOCTOR", "ACTIVE", "CONSULTATION_ENDED", "SUMMARY_FILED":
	case "FLEET_ASSIGNED", "EN_ROUTE_PICKUP", "ON_SCENE", "EN_ROUTE_HOSPITAL":
		return false, fmt.Errorf("cannot settle ambulance order in transit (%s)", o.Status)
	default:
		return false, fmt.Errorf("cannot settle %s order in %s state", s.source, o.Status)
	}
	if o.RefundReason != nil && *o.RefundReason == gatewayRefundReason && s.kind != AmbulanceType {
		return s.persist(ctx, tx, o.Ref, "REFUNDED", o.RefundReason, &data.At)
	}
	if !o.Amount.Equal(data.Amount) {
		return s.requireRefund(ctx, tx, o.Ref, data.At, "AMOUNT_MISMATCH")
	}
	switch o.Status {
	case s.pending:
		return s.confirm(ctx, tx, o.Ref, data.At)
	case "CREATED", "EXPIRED", "CANCELLED", "SEARCHING_FLEET", "NO_FLEET_AVAILABLE":
		return s.requireRefund(ctx, tx, o.Ref, data.At, "ORDER_NOT_PAYABLE")
	case "REQUIRES_REFUND":
		if o.RefundReason == nil {
			return s.requireRefund(ctx, tx, o.Ref, data.At, "ORDER_NOT_PAYABLE")
		}
	}
	_, err := s.persist(ctx, tx, o.Ref, o.Status, o.RefundReason, &data.At)
	return false, err
}

func (s Store) confirm(ctx context.Context, tx pgx.Tx, id uuid.UUID, at time.Time) (bool, error) {
	if s.kind != BookingType {
		return s.persist(ctx, tx, id, s.confirmed, nil, &at)
	}
	var changed bool
	err := pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) error {
		var err error
		changed, err = s.persist(ctx, sp, id, s.confirmed, nil, &at)
		return err
	})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23P01" {
		return s.requireRefund(ctx, tx, id, at, "LATE_SETTLEMENT_OVERLAP_REFUND")
	}
	return changed, err
}

func (s Store) requireRefund(ctx context.Context, tx pgx.Tx, id uuid.UUID, paidAt time.Time, reason string) (bool, error) {
	return s.persist(ctx, tx, id, "REQUIRES_REFUND", &reason, &paidAt)
}

func (s Store) persist(ctx context.Context, tx pgx.Tx, id uuid.UUID, status string, reason *string, paidAt *time.Time) (bool, error) {
	before, err := s.Read(ctx, tx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	query := "UPDATE " + s.table + " SET status = $2::" + s.enum + ", refund_reason = COALESCE($3, refund_reason), paid_at = COALESCE($4, paid_at), updated_at = CURRENT_TIMESTAMP WHERE id = $1"
	tag, err := tx.Exec(ctx, query, id, status, reason, paidAt)
	if err != nil || tag.RowsAffected() == 0 {
		return false, err
	}
	return true, s.appendOrder(ctx, tx, id, before.Status == status)
}
