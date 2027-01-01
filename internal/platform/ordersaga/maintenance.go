package ordersaga

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func (s Store) ExpirePending(ctx context.Context, tx pgx.Tx) ([]uuid.UUID, error) {
	return s.ChangeDue(ctx, tx, "status = 'PENDING_PAYMENT' AND created_at < CURRENT_TIMESTAMP - INTERVAL '17 minutes'", "EXPIRED", nil)
}

func (s Store) ChangeDue(ctx context.Context, tx pgx.Tx, condition, status string, reason *string) ([]uuid.UUID, error) {
	query := "SELECT id FROM " + s.table + " WHERE " + condition + " ORDER BY id LIMIT 100 FOR NO KEY UPDATE SKIP LOCKED"
	rows, err := tx.Query(ctx, query)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if _, err := s.persist(ctx, tx, id, status, reason, nil); err != nil {
			return nil, err
		}
		o, err := s.Read(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		if err := AuditChange(s.source)(ctx, tx, o); err != nil {
			return nil, err
		}
	}
	return ids, nil
}
