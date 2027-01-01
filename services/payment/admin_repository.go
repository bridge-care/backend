package payment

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
