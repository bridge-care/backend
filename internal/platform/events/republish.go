package events

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const replayPageSize = 200

func RepublishRows(ctx context.Context, pool *pgxpool.Pool, table string, appendEvent func(context.Context, pgx.Tx, uuid.UUID) error) error {
	var cursor *uuid.UUID
	for {
		next, err := replayPage(ctx, pool, table, appendEvent, cursor)
		if err != nil || next == nil {
			return err
		}
		cursor = next
	}
}
func replayPage(ctx context.Context, pool *pgxpool.Pool, table string, appendEvent func(context.Context, pgx.Tx, uuid.UUID) error, cursor *uuid.UUID) (*uuid.UUID, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	ids, err := replayIDs(ctx, tx, table, cursor)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if err := appendEvent(ctx, tx, id); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	if len(ids) < replayPageSize {
		return nil, nil
	}
	return &ids[len(ids)-1], nil
}

func replayIDs(ctx context.Context, tx pgx.Tx, table string, cursor *uuid.UUID) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, "SELECT id FROM "+table+" WHERE ($1::uuid IS NULL OR id > $1) ORDER BY id LIMIT $2 FOR NO KEY UPDATE", cursor, replayPageSize)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
