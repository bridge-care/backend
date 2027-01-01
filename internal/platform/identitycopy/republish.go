package identitycopy

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const replayPageSize = 200

type replayTarget struct {
	name, table string
	appendEvent func(context.Context, pgx.Tx, uuid.UUID) error
}

func Republish(ctx context.Context, pool *pgxpool.Pool, only string) error {
	targets, err := replayTargets(only)
	if err != nil {
		return err
	}
	for _, target := range targets {
		var cursor *uuid.UUID
		for {
			cursor, err = replayPage(ctx, pool, target, cursor)
			if err != nil {
				return fmt.Errorf("republish identity %s: %w", target.name, err)
			}
			if cursor == nil {
				break
			}
		}
	}
	return nil
}

func replayTargets(only string) ([]replayTarget, error) {
	all := []replayTarget{{"users", users, AppendUser}, {"providers", providers, AppendProvider}, {"files", files, AppendFile}}
	if only == "" {
		return all, nil
	}
	selected := make(map[string]bool)
	for _, name := range strings.Split(only, ",") {
		name = strings.TrimSpace(name)
		switch name {
		case "users", "providers", "files":
			selected[name] = true
		default:
			return nil, fmt.Errorf("invalid republish target %q; choose users, providers, or files", name)
		}
	}
	var targets []replayTarget
	for _, target := range all {
		if selected[target.name] {
			targets = append(targets, target)
		}
	}
	return targets, nil
}

func replayPage(ctx context.Context, pool *pgxpool.Pool, target replayTarget, cursor *uuid.UUID) (*uuid.UUID, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	ids, err := replayIDs(ctx, tx, target.table, cursor)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if err := target.appendEvent(ctx, tx, id); err != nil {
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
