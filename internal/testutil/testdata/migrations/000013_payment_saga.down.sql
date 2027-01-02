DROP INDEX idx_ledger_latest;
DROP TABLE ledger_opening_balance;
DROP INDEX idx_payments_patient_created;
DROP INDEX idx_ambulance_billing_due;
DROP TABLE payment_orders;
ALTER TABLE payments DROP COLUMN patient_id, DROP COLUMN settlement_announced_at, DROP COLUMN settlement_retry_count, DROP COLUMN snap_claim_id, DROP COLUMN snap_claim_until;
ALTER TABLE home_care_bookings DROP COLUMN paid_at, DROP COLUMN refund_reason;
ALTER TABLE consultations DROP COLUMN paid_at, DROP COLUMN refund_reason;
ALTER TABLE ambulance_requests DROP COLUMN paid_at, DROP COLUMN refund_reason, DROP COLUMN billing_status, DROP COLUMN billing_attempts, DROP COLUMN billing_next_attempt_at;
