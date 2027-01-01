CREATE EXTENSION IF NOT EXISTS "uuid-ossp";

CREATE TYPE payment_gateway_status_enum AS ENUM (
    'PENDING',
    'SETTLEMENT',
    'CAPTURE',
    'DENY',
    'CANCEL',
    'EXPIRE',
    'REFUND',
    'CHARGEBACK'
);

CREATE TYPE ledger_entry_type_enum AS ENUM (
    'DEBIT',
    'CREDIT'
);

CREATE OR REPLACE FUNCTION update_timestamp_column()
RETURNS TRIGGER AS $$
BEGIN
    NEW.updated_at = CURRENT_TIMESTAMP;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TABLE payments (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    order_id VARCHAR(128) NOT NULL,
    booking_id UUID,
    consultation_id UUID,
    ambulance_request_id UUID,
    gross_amount NUMERIC(12, 2) NOT NULL,
    currency VARCHAR(8) NOT NULL DEFAULT 'IDR',
    payment_type VARCHAR(64),
    transaction_status payment_gateway_status_enum NOT NULL DEFAULT 'PENDING',
    payment_token VARCHAR(255),
    redirect_url TEXT,
    settlement_time TIMESTAMPTZ,
    expiry_time TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT uq_payments_order UNIQUE (order_id),
    CONSTRAINT chk_payments_single_target CHECK (
        (booking_id IS NOT NULL)::int +
        (consultation_id IS NOT NULL)::int +
        (ambulance_request_id IS NOT NULL)::int = 1
    )
);

CREATE TABLE payment_webhook_events (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    order_id VARCHAR(128) NOT NULL,
    transaction_status VARCHAR(64) NOT NULL,
    payload_hash VARCHAR(128) NOT NULL,
    raw_payload JSONB NOT NULL,
    processed_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT uq_webhook_order_status UNIQUE (order_id, transaction_status)
);

CREATE TABLE financial_ledger_entries (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    payment_id UUID,
    order_id VARCHAR(128) NOT NULL,
    entry_type ledger_entry_type_enum NOT NULL,
    amount NUMERIC(12, 2) NOT NULL,
    balance_after NUMERIC(12, 2) NOT NULL,
    reason_code VARCHAR(64) NOT NULL,
    description TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT fk_ledger_payment FOREIGN KEY (payment_id) REFERENCES payments (id) ON DELETE SET NULL
);

CREATE INDEX idx_payments_lookup ON payments (order_id, transaction_status);
CREATE INDEX idx_ledger_order ON financial_ledger_entries (order_id);

CREATE TRIGGER trg_payments_updated_at
BEFORE UPDATE ON payments
FOR EACH ROW EXECUTE FUNCTION update_timestamp_column();

ALTER TABLE payments ALTER COLUMN order_id TYPE VARCHAR(50);
ALTER TABLE payments ALTER COLUMN payment_token TYPE VARCHAR(128);
ALTER TABLE payments ALTER COLUMN currency TYPE CHAR(3);

CREATE INDEX IF NOT EXISTS idx_payments_order_status ON payments (order_id, transaction_status);

ALTER TABLE payment_webhook_events ALTER COLUMN order_id TYPE VARCHAR(50);
ALTER TABLE payment_webhook_events ALTER COLUMN transaction_status TYPE VARCHAR(30);

ALTER TABLE financial_ledger_entries ALTER COLUMN order_id TYPE VARCHAR(50);
ALTER TABLE financial_ledger_entries ALTER COLUMN reason_code TYPE VARCHAR(30);

CREATE INDEX IF NOT EXISTS idx_ledger_order_cursor ON financial_ledger_entries (order_id, created_at DESC, id DESC);

ALTER TABLE financial_ledger_entries ALTER COLUMN reason_code TYPE VARCHAR(50);

CREATE INDEX IF NOT EXISTS idx_payments_booking
    ON payments (booking_id);

CREATE INDEX IF NOT EXISTS idx_payments_consultation
    ON payments (consultation_id);

CREATE INDEX IF NOT EXISTS idx_payments_ambulance_request
    ON payments (ambulance_request_id);

CREATE INDEX IF NOT EXISTS idx_financial_ledger_payment
    ON financial_ledger_entries (payment_id);

CREATE UNIQUE INDEX IF NOT EXISTS uq_payments_active_booking
    ON payments (booking_id)
    WHERE booking_id IS NOT NULL AND transaction_status IN ('PENDING', 'SETTLEMENT', 'CAPTURE');

CREATE UNIQUE INDEX IF NOT EXISTS uq_payments_active_consultation
    ON payments (consultation_id)
    WHERE consultation_id IS NOT NULL AND transaction_status IN ('PENDING', 'SETTLEMENT', 'CAPTURE');

CREATE UNIQUE INDEX IF NOT EXISTS uq_payments_active_ambulance
    ON payments (ambulance_request_id)
    WHERE ambulance_request_id IS NOT NULL AND transaction_status IN ('PENDING', 'SETTLEMENT', 'CAPTURE');

CREATE UNIQUE INDEX IF NOT EXISTS uq_financial_ledger_settlement_credit
    ON financial_ledger_entries (payment_id)
    WHERE payment_id IS NOT NULL
      AND entry_type = 'CREDIT'
      AND reason_code IN ('PAYMENT_SETTLEMENT', 'LATE_SETTLEMENT_OVERLAP_REFUND');

ALTER TABLE payments
    ADD CONSTRAINT chk_payments_gross_amount_positive CHECK (gross_amount > 0);
ALTER TABLE financial_ledger_entries
    ADD CONSTRAINT chk_ledger_amount_positive CHECK (amount > 0);

ALTER TABLE payments
    ADD COLUMN patient_id UUID,
    ADD COLUMN settlement_announced_at TIMESTAMPTZ,
    ADD COLUMN settlement_retry_count INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN snap_claim_id UUID,
    ADD COLUMN snap_claim_until TIMESTAMPTZ;

CREATE TABLE payment_orders (
    order_type VARCHAR(12) NOT NULL CHECK (order_type IN ('BOOKING', 'CONSULTATION', 'AMBULANCE')),
    order_ref UUID NOT NULL,
    patient_id UUID NOT NULL,
    status VARCHAR(32) NOT NULL,
    amount NUMERIC(12, 2) NOT NULL,
    refund_reason VARCHAR(64),
    paid_at TIMESTAMPTZ,
    version BIGINT NOT NULL DEFAULT 0,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (order_type, order_ref)
);

CREATE TABLE ledger_opening_balance (
    singleton BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (singleton),
    created_at TIMESTAMPTZ NOT NULL,
    balance_after NUMERIC NOT NULL
);

CREATE INDEX idx_ledger_latest ON financial_ledger_entries (created_at DESC, id DESC) INCLUDE (balance_after);
CREATE INDEX idx_payments_patient_created ON payments (patient_id, created_at DESC);

CREATE TABLE IF NOT EXISTS outbox (
    id UUID PRIMARY KEY,
    seq BIGINT GENERATED ALWAYS AS IDENTITY,
    source VARCHAR(30) NOT NULL,
    name VARCHAR(50) NOT NULL,
    aggregate_id VARCHAR(64) NOT NULL,
    payload JSONB NOT NULL,
    trace_context JSONB NOT NULL DEFAULT '{}'::jsonb,
    occurred_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    last_error TEXT,
    published_at TIMESTAMPTZ,
    CONSTRAINT uq_outbox_seq UNIQUE (seq)
);

CREATE INDEX IF NOT EXISTS idx_outbox_pending
    ON outbox (seq)
    WHERE published_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_outbox_published
    ON outbox (published_at)
    WHERE published_at IS NOT NULL;

CREATE TABLE IF NOT EXISTS inbox (
    consumer VARCHAR(60) NOT NULL,
    event_id UUID NOT NULL,
    processed_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT pk_inbox PRIMARY KEY (consumer, event_id)
);

CREATE INDEX IF NOT EXISTS idx_inbox_processed
    ON inbox (processed_at);

CREATE TABLE IF NOT EXISTS dead_events (
    consumer VARCHAR(60) NOT NULL,
    event_id UUID NOT NULL,
    source VARCHAR(30) NOT NULL,
    name VARCHAR(50) NOT NULL,
    envelope JSONB NOT NULL,
    attempts INTEGER NOT NULL CHECK (attempts > 0),
    last_error TEXT NOT NULL,
    occurred_at TIMESTAMPTZ NOT NULL,
    failed_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT pk_dead_events PRIMARY KEY (consumer, event_id)
);

CREATE INDEX IF NOT EXISTS idx_dead_events_failed
    ON dead_events (failed_at);
