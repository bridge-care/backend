package payment

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func InitializeLedgerOpeningBalance(ctx context.Context, pool *pgxpool.Pool) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", ledgerLockID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO ledger_opening_balance (created_at,balance_after)
			SELECT COALESCE(max(created_at), '-infinity'::timestamptz),
			       COALESCE(SUM(CASE WHEN entry_type = 'CREDIT' THEN amount ELSE -amount END), 0)
			FROM financial_ledger_entries
			ON CONFLICT (singleton) DO UPDATE SET created_at=EXCLUDED.created_at, balance_after=EXCLUDED.balance_after
		`)
		return err
	})
}
