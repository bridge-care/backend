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
    CONSTRAINT fk_payments_booking FOREIGN KEY (booking_id) REFERENCES home_care_bookings (id),
    CONSTRAINT fk_payments_consultation FOREIGN KEY (consultation_id) REFERENCES consultations (id),
    CONSTRAINT fk_payments_ambulance FOREIGN KEY (ambulance_request_id) REFERENCES ambulance_requests (id),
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
