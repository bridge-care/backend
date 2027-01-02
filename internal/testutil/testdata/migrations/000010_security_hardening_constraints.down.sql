ALTER TABLE provider_services
    DROP CONSTRAINT IF EXISTS chk_provider_services_custom_rate_positive;

ALTER TABLE service_catalogs
    DROP CONSTRAINT IF EXISTS chk_services_base_rate_positive;

ALTER TABLE healthcare_providers
    DROP CONSTRAINT IF EXISTS chk_providers_hourly_rate_positive;

ALTER TABLE consultations
    DROP CONSTRAINT IF EXISTS chk_consultations_price_positive;

ALTER TABLE home_care_bookings
    DROP CONSTRAINT IF EXISTS chk_bookings_prices_positive;

ALTER TABLE financial_ledger_entries
    DROP CONSTRAINT IF EXISTS chk_ledger_amount_positive;

ALTER TABLE payments
    DROP CONSTRAINT IF EXISTS chk_payments_gross_amount_positive;

ALTER TABLE home_care_bookings
    DROP CONSTRAINT IF EXISTS exclude_provider_overlapping_confirmed_bookings;

ALTER TABLE home_care_bookings
    ADD CONSTRAINT exclude_provider_overlapping_confirmed_bookings EXCLUDE USING gist (
        healthcare_provider_id WITH =,
        booking_period WITH &&
    ) WHERE (status IN ('CONFIRMED', 'IN_TRANSIT', 'IN_SERVICE'));

DROP INDEX IF EXISTS uq_ambulance_active_patient;
DROP INDEX IF EXISTS uq_financial_ledger_settlement_credit;
DROP INDEX IF EXISTS uq_payments_active_ambulance;
DROP INDEX IF EXISTS uq_payments_active_consultation;
DROP INDEX IF EXISTS uq_payments_active_booking;
DROP INDEX IF EXISTS idx_uploaded_files_uploader;
DROP TABLE IF EXISTS uploaded_files;
