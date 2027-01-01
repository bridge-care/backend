package payment_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/services/payment"
)

func TestPaymentSagaMigrationWithLegacyOrders(t *testing.T) {
	env := testutil.SetupIsolatedTestEnv(t)
	ctx := t.Context()
	if err := database.SeedAll(ctx, env.PGPool); err != nil {
		t.Fatal(err)
	}
	dir := testutil.MigrationsDir()
	files, err := filepath.Glob(filepath.Join(dir, "*.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if err := database.RollbackMigration(ctx, env.PGPool, dir, len(files)-12); err != nil {
		t.Fatal(err)
	}
	if _, err := env.PGPool.Exec(ctx, `
		INSERT INTO home_care_bookings (id, booking_code, patient_id, healthcare_provider_id, booking_period, service_address, service_latitude, service_longitude, base_price, total_price, status)
		VALUES ('b0000000-0000-0000-0000-000000000001', 'LEGACY-B3-B', '60000000-0000-0000-0000-000000000006', '31000000-0000-0000-0000-000000000003', tstzrange(now(), now() + interval '1 hour'), 'Jakarta', -6.2, 106.8, 200000, 200000, 'CONFIRMED');
		INSERT INTO consultations (id, consultation_code, patient_id, doctor_id, price, status)
		VALUES ('c0000000-0000-0000-0000-000000000001', 'LEGACY-B3-C', '60000000-0000-0000-0000-000000000006', '21000000-0000-0000-0000-000000000002', 150000, 'PAID_WAITING_DOCTOR');
		INSERT INTO ambulance_requests (id, request_code, patient_id, pickup_address, pickup_latitude, pickup_longitude, status, total_fare)
		VALUES ('a0000000-0000-0000-0000-000000000001', 'LEGACY-B3-A', '60000000-0000-0000-0000-000000000006', 'Jakarta', -6.2, 106.8, 'COMPLETED', 180000),
		       ('a0000000-0000-0000-0000-000000000002', 'LEGACY-B3-MISSING', '60000000-0000-0000-0000-000000000006', 'Jakarta', -6.2, 106.8, 'ARRIVED_HOSPITAL', 180000),
 ('a0000000-0000-0000-0000-000000000003', 'LEGACY-B3-UNISSUED', '60000000-0000-0000-0000-000000000006', 'Jakarta', -6.2, 106.8, 'ARRIVED_HOSPITAL', 180000),
		       ('a0000000-0000-0000-0000-000000000004', 'LEGACY-B3-PAID-ARRIVAL', '60000000-0000-0000-0000-000000000006', 'Jakarta', -6.2, 106.8, 'ARRIVED_HOSPITAL', 180000);
		INSERT INTO payments (order_id, booking_id, consultation_id, ambulance_request_id, gross_amount, transaction_status, settlement_time, expiry_time, updated_at)
		VALUES ('LEGACY-B3-B', 'b0000000-0000-0000-0000-000000000001', NULL, NULL, 200000, 'SETTLEMENT', NULL, now(), '2026-12-31T00:00:00Z'),
		       ('LEGACY-B3-C', NULL, 'c0000000-0000-0000-0000-000000000001', NULL, 150000, 'CAPTURE', NULL, now(), '2026-12-31T00:00:00Z'),
		       ('LEGACY-B3-A', NULL, NULL, 'a0000000-0000-0000-0000-000000000001', 180000, 'SETTLEMENT', '2026-12-31T00:00:00Z', now(), '2026-12-31T01:00:00Z'),
 ('LEGACY-B3-UNISSUED', NULL, NULL, 'a0000000-0000-0000-0000-000000000003', 180000, 'PENDING', NULL, now(), now()),
		       ('LEGACY-B3-PAID-ARRIVAL', NULL, NULL, 'a0000000-0000-0000-0000-000000000004', 180000, 'SETTLEMENT', '2026-12-31T00:00:00Z', now(), '2026-12-31T01:00:00Z');
	`); err != nil {
		t.Fatal(err)
	}
	if err := database.RunMigrations(ctx, env.PGPool, os.DirFS(dir)); err != nil {
		t.Fatal(err)
	}
	var ok bool
	if err := env.PGPool.QueryRow(ctx, `
		SELECT (SELECT count(*) FROM payment_orders) = 6
		   AND (SELECT count(*) FROM payments WHERE patient_id = '60000000-0000-0000-0000-000000000006') = 5
		   AND (SELECT count(*) FROM payments WHERE order_id IN ('LEGACY-B3-B', 'LEGACY-B3-C', 'LEGACY-B3-A', 'LEGACY-B3-PAID-ARRIVAL') AND settlement_time = '2026-12-31T00:00:00Z') = 4
		   AND EXISTS (SELECT 1 FROM payments WHERE order_id = 'LEGACY-B3-UNISSUED' AND settlement_time IS NULL)
		   AND EXISTS (SELECT 1 FROM home_care_bookings WHERE booking_code = 'LEGACY-B3-B' AND paid_at = '2026-12-31T00:00:00Z')
		   AND EXISTS (SELECT 1 FROM consultations WHERE consultation_code = 'LEGACY-B3-C' AND paid_at = '2026-12-31T00:00:00Z')
		   AND EXISTS (SELECT 1 FROM ambulance_requests WHERE request_code = 'LEGACY-B3-A' AND billing_status = 'ISSUED' AND paid_at = '2026-12-31T00:00:00Z')
		   AND EXISTS (SELECT 1 FROM ambulance_requests WHERE request_code = 'LEGACY-B3-MISSING' AND billing_status = 'PENDING' AND billing_next_attempt_at IS NOT NULL)
 AND EXISTS (SELECT 1 FROM ambulance_requests WHERE request_code = 'LEGACY-B3-PAID-ARRIVAL' AND billing_status = 'ISSUED' AND paid_at IS NULL)
		   AND EXISTS (SELECT 1 FROM ambulance_requests WHERE request_code = 'LEGACY-B3-UNISSUED' AND billing_status = 'PENDING' AND billing_next_attempt_at IS NOT NULL)
	`).Scan(&ok); err != nil || !ok {
		t.Fatalf("invalid saga data after rollback and reapply: %v", err)
	}
}

func TestPaymentSagaLedgerLegacyTimestampTie(t *testing.T) {
	env := testutil.SetupIsolatedTestEnv(t)
	ctx := t.Context()
	dir := testutil.MigrationsDir()
	files, err := filepath.Glob(filepath.Join(dir, "*.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if err := database.RollbackMigration(ctx, env.PGPool, dir, len(files)-12); err != nil {
		t.Fatal(err)
	}
	if _, err := env.PGPool.Exec(ctx, `
		INSERT INTO financial_ledger_entries (id, order_id, entry_type, amount, balance_after, reason_code, created_at) VALUES
		('ffffffff-ffff-ffff-ffff-ffffffffffff', 'first', 'CREDIT', 100, 100, 'PAYMENT_SETTLEMENT', '2026-12-31T00:00:00Z'),
		('00000000-0000-0000-0000-000000000001', 'second', 'DEBIT', 30, 70, 'MANUAL_ADMIN_REFUND', '2026-12-31T00:00:00Z')
	`); err != nil {
		t.Fatal(err)
	}
	if err := database.RunMigrations(ctx, env.PGPool, os.DirFS(dir)); err != nil {
		t.Fatal(err)
	}
	repo := payment.NewRepository(env.PGPool)
	for _, orderID := range []string{"third", "fourth"} {
		err := pgx.BeginFunc(ctx, env.PGPool, func(tx pgx.Tx) error {
			return repo.AppendChainedLedgerTx(ctx, tx, nil, orderID, "CREDIT", decimal.NewFromInt(20), "PAYMENT_SETTLEMENT", "")
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	var ok bool
	if err := env.PGPool.QueryRow(ctx, `
		SELECT first.balance_after = 100 AND second.balance_after = 70 AND first.created_at = second.created_at
		AND third.balance_after = 90 AND fourth.balance_after = 110 AND second.created_at < third.created_at AND third.created_at < fourth.created_at
		AND fourth.balance_after = (SELECT SUM(CASE WHEN entry_type = 'CREDIT' THEN amount ELSE -amount END) FROM financial_ledger_entries)
		FROM financial_ledger_entries first, financial_ledger_entries second, financial_ledger_entries third, financial_ledger_entries fourth
		WHERE first.order_id = 'first' AND second.order_id = 'second' AND third.order_id = 'third' AND fourth.order_id = 'fourth'
	`).Scan(&ok); err != nil || !ok {
		t.Fatalf("ledger chain did not continue from legacy total without changing old rows: %v", err)
	}
}
