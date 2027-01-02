CREATE TABLE IF NOT EXISTS uploaded_files (
    id UUID PRIMARY KEY,
    uploader_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    stored_filename VARCHAR(64) NOT NULL,
    mime_type VARCHAR(64) NOT NULL,
    size_bytes BIGINT NOT NULL CHECK (size_bytes > 0),
    purpose VARCHAR(30) NOT NULL DEFAULT 'GENERAL',
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT uq_uploaded_files_filename UNIQUE (stored_filename)
);

CREATE INDEX IF NOT EXISTS idx_uploaded_files_uploader
    ON uploaded_files (uploader_id);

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

CREATE UNIQUE INDEX IF NOT EXISTS uq_ambulance_active_patient
    ON ambulance_requests (patient_id)
    WHERE status IN ('SEARCHING_FLEET', 'FLEET_ASSIGNED', 'EN_ROUTE_PICKUP', 'ON_SCENE', 'EN_ROUTE_HOSPITAL');

ALTER TABLE home_care_bookings
    DROP CONSTRAINT IF EXISTS exclude_provider_overlapping_confirmed_bookings;

ALTER TABLE home_care_bookings
    ADD CONSTRAINT exclude_provider_overlapping_confirmed_bookings EXCLUDE USING gist (
        healthcare_provider_id WITH =,
        booking_period WITH &&
    ) WHERE (status IN ('CONFIRMED', 'IN_TRANSIT', 'IN_SERVICE', 'COMPLETED'));

ALTER TABLE payments
    ADD CONSTRAINT chk_payments_gross_amount_positive CHECK (gross_amount > 0);

ALTER TABLE financial_ledger_entries
    ADD CONSTRAINT chk_ledger_amount_positive CHECK (amount > 0);

ALTER TABLE home_care_bookings
    ADD CONSTRAINT chk_bookings_prices_positive CHECK (base_price > 0 AND total_price > 0);

ALTER TABLE consultations
    ADD CONSTRAINT chk_consultations_price_positive CHECK (price > 0);

ALTER TABLE healthcare_providers
    ADD CONSTRAINT chk_providers_hourly_rate_positive CHECK (hourly_rate > 0);

ALTER TABLE service_catalogs
    ADD CONSTRAINT chk_services_base_rate_positive CHECK (base_rate > 0);

ALTER TABLE provider_services
    ADD CONSTRAINT chk_provider_services_custom_rate_positive CHECK (custom_rate IS NULL OR custom_rate > 0);
