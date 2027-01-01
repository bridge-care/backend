package ordersaga

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/platform/events"
)

func AuditChange(logger audit.Logger) AfterChange {
	return func(ctx context.Context, _ pgx.Tx, o Order) error {
		events.AfterCommit(ctx, func(context.Context) { RecordChange(logger, o) })
		return nil
	}
}

func RecordChange(logger audit.Logger, o Order) {
	if logger != nil {
		logger.RecordAsync(audit.Entry{ActorName: "PAYMENT_SAGA", UserRole: "SYSTEM", Action: "ORDER_PAYMENT_CHANGED",
			Description: "Status pesanan berubah setelah event pembayaran", EntityType: o.Type, EntityID: o.Ref.String(),
			Changes: map[string]any{"status": o.Status, "refund_reason": o.RefundReason}})
	}
}
