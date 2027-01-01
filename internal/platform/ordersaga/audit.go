package ordersaga

import (
	"context"
	"errors"
	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

func AuditChange(source string) AfterChange {
	return func(ctx context.Context, tx pgx.Tx, o Order) error {
		return audit.Append(ctx, tx, source, audit.Entry{UserRole: "SYSTEM", Action: "ORDER_PAYMENT_CHANGED", EntityType: o.Type, EntityID: o.Ref.String(), Changes: map[string]any{"status": o.Status, "refund_reason": o.RefundReason}})
	}
}

func (s Store) AppendAudited(ctx context.Context, tx pgx.Tx, id uuid.UUID, entry audit.Entry) error {
	if err := s.Append(ctx, tx, id); err != nil {
		return err
	}
	return audit.Append(ctx, tx, s.source, entry)
}

func AuditAmbulanceBilling(ctx context.Context, tx pgx.Tx, id uuid.UUID, orderID string) error {
	var amount decimal.Decimal
	err := tx.QueryRow(ctx, `UPDATE ambulance_requests SET billing_audited = TRUE
 WHERE id = $1 AND billing_status = 'ISSUED' AND NOT billing_audited RETURNING COALESCE(total_fare, 0)`, id).Scan(&amount)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return audit.Append(ctx, tx, "ambulance", audit.Entry{UserRole: "SYSTEM", Action: "AMBULANCE_BILLED", EntityType: "PAYMENT", EntityID: orderID, Changes: map[string]any{"total_fare": amount}})
}
