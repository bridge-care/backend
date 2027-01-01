package admin

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
)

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

func (r *Repository) GetOperationalMetrics(ctx context.Context) (*OperationalMetrics, error) {
	var m OperationalMetrics
	var refundBookings, refundConsultations, refundAmbulance int64
	err := r.pool.QueryRow(ctx, `
		SELECT
			(SELECT COUNT(*) FROM home_care_bookings WHERE status IN ('CONFIRMED', 'IN_TRANSIT', 'IN_SERVICE')),
			(SELECT COUNT(*) FROM consultations WHERE status IN ('PAID_WAITING_DOCTOR', 'ACTIVE')),
			(SELECT COUNT(*) FROM ambulance_requests WHERE status IN ('SEARCHING_FLEET', 'FLEET_ASSIGNED', 'EN_ROUTE_PICKUP', 'ON_SCENE', 'EN_ROUTE_HOSPITAL')),
			(SELECT COUNT(*) FROM healthcare_providers WHERE verification_status = 'PENDING'),
			(SELECT COUNT(*) FROM home_care_bookings WHERE status = 'REQUIRES_REFUND'),
			(SELECT COUNT(*) FROM consultations WHERE status = 'REQUIRES_REFUND'),
			(SELECT COUNT(*) FROM ambulance_requests WHERE status = 'REQUIRES_REFUND'),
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
		&refundAmbulance,
		&m.AvailableFleets,
		&m.DispatchedFleets,
		&m.LedgerBalance,
	)
	if err != nil {
		return nil, fmt.Errorf("get operational metrics error: %w", err)
	}
	m.RequiresRefundCount = refundBookings + refundConsultations + refundAmbulance
	return &m, nil
}
