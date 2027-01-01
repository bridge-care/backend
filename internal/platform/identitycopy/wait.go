package identitycopy

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrNotReady = errors.New("identity data is temporarily unavailable")

func RequireRow(ctx context.Context, tx pgx.Tx, query string, args ...any) error {
	var found int
	err := tx.QueryRow(ctx, query, args...).Scan(&found)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotReady
	}
	return err
}

func WaitForMatch(ctx context.Context, pool *pgxpool.Pool, query string, args ...any) error {
	var found int
	return WaitForRow(ctx, pool, query, args, &found)
}

func WaitForRow(ctx context.Context, pool *pgxpool.Pool, query string, args []any, dest ...any) error {
	return waitForRow(ctx, func(ctx context.Context) error { return pool.QueryRow(ctx, query, args...).Scan(dest...) })
}

func waitForRow(ctx context.Context, read func(context.Context) error) error {
	waitCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	retry := time.NewTicker(50 * time.Millisecond)
	defer retry.Stop()
	for waitCtx.Err() == nil {
		err := read(waitCtx)
		if !errors.Is(err, pgx.ErrNoRows) {
			if waitCtx.Err() != nil && errors.Is(err, waitCtx.Err()) {
				break
			}
			return err
		}
		select {
		case <-waitCtx.Done():
		case <-retry.C:
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return ErrNotReady
}
