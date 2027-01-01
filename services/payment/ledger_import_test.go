package payment

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/testutil"
)

func TestPaymentLedgerBalanceAfterLegacyCopy(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	ctx := t.Context()
	if _, err := env.PGPool.Exec(ctx, "CREATE DATABASE payment_ledger_test"); err != nil {
		t.Fatal(err)
	}
	cfg := env.PGPool.Config()
	cfg.ConnConfig.Database = "payment_ledger_test"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := database.RunServiceMigrations(ctx, pool, os.DirFS(filepath.Join(testutil.BackendRoot(), "services/payment/migrations"))); err != nil {
		t.Fatal(err)
	}
	if err := RepublishLedger(ctx, pool); err != nil {
		t.Fatal(err)
	}
	var balance decimal.Decimal
	if err := pool.QueryRow(ctx, `SELECT (payload->>'balance_after')::numeric FROM outbox WHERE name='ledger_posted'`).Scan(&balance); err != nil || !balance.IsZero() {
		t.Fatalf("fresh ledger balance: %v, %v", balance, err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO financial_ledger_entries (order_id,entry_type,amount,balance_after,reason_code,created_at)
	    VALUES ('old-credit','CREDIT',150,900,'LEGACY','2020-01-01'),('old-debit','DEBIT',50,850,'LEGACY','2020-01-02')`); err != nil {
		t.Fatal(err)
	}
	if err := InitializeLedgerOpeningBalance(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT balance_after FROM ledger_opening_balance WHERE singleton AND created_at='2020-01-02'`).Scan(&balance); err != nil || !balance.Equal(decimal.NewFromInt(100)) {
		t.Fatalf("copied ledger opening balance: %v, %v", balance, err)
	}
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		return NewRepository(pool).AppendChainedLedgerTx(ctx, tx, nil, "new-credit", "CREDIT", decimal.NewFromInt(125), "TEST", "")
	}); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT balance_after FROM financial_ledger_entries WHERE order_id='new-credit'`).Scan(&balance); err != nil || !balance.Equal(decimal.NewFromInt(225)) {
		t.Fatalf("first new ledger balance: %v, %v", balance, err)
	}
}
