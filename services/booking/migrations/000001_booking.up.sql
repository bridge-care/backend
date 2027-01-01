CREATE EXTENSION IF NOT EXISTS "uuid-ossp";
CREATE EXTENSION IF NOT EXISTS btree_gist;

CREATE TYPE user_role_enum AS ENUM (
    'PATIENT',
    'DOCTOR',
    'NURSE',
    'PHYSIOTHERAPIST',
    'AMBULANCE_DRIVER',
    'DISPATCHER',
    'ADMIN'
);

CREATE TYPE booking_status_enum AS ENUM (
    'CREATED',
    'PENDING_PAYMENT',
    'CONFIRMED',
    'IN_TRANSIT',
    'IN_SERVICE',
    'COMPLETED',
    'CANCELLED',
    'EXPIRED',
    'REQUIRES_REFUND',
    'REFUNDED'
);

CREATE OR REPLACE FUNCTION update_timestamp_column()
RETURNS TRIGGER AS $$
BEGIN
    NEW.updated_at = CURRENT_TIMESTAMP;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TABLE service_catalogs (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    service_name VARCHAR(100) NOT NULL,
    category VARCHAR(50) NOT NULL,
    description TEXT,
    base_rate NUMERIC(12, 2) NOT NULL,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_services_base_rate_positive CHECK (base_rate > 0),
    CONSTRAINT uq_service_catalogs_name UNIQUE (service_name)
);

CREATE TABLE provider_services (
    provider_id UUID NOT NULL,
    service_id UUID NOT NULL,
    custom_rate NUMERIC(12, 2),
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (provider_id, service_id),
    CONSTRAINT chk_provider_services_custom_rate_positive CHECK (custom_rate IS NULL OR custom_rate > 0),
    CONSTRAINT fk_provider_services_service FOREIGN KEY (service_id) REFERENCES service_catalogs (id) ON DELETE CASCADE
);

CREATE TABLE home_care_bookings (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    booking_code VARCHAR(30) NOT NULL,
    patient_id UUID NOT NULL,
    healthcare_provider_id UUID NOT NULL,
    service_id UUID,
    booking_period TSTZRANGE NOT NULL,
    service_address TEXT NOT NULL,
    service_latitude NUMERIC(10, 7) NOT NULL,
    service_longitude NUMERIC(10, 7) NOT NULL,
    base_price NUMERIC(12, 2) NOT NULL,
    total_price NUMERIC(12, 2) NOT NULL,
    status booking_status_enum NOT NULL DEFAULT 'CREATED',
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    paid_at TIMESTAMPTZ,
    refund_reason VARCHAR(64),
    CONSTRAINT chk_bookings_prices_positive CHECK (base_price > 0 AND total_price > 0),
    CONSTRAINT uq_bookings_code UNIQUE (booking_code),
    CONSTRAINT fk_bookings_service FOREIGN KEY (service_id) REFERENCES service_catalogs (id),
    CONSTRAINT exclude_provider_overlapping_confirmed_bookings EXCLUDE USING gist (
        healthcare_provider_id WITH =,
        booking_period WITH &&
    ) WHERE (status IN ('CONFIRMED', 'IN_TRANSIT', 'IN_SERVICE', 'COMPLETED'))
);

CREATE TABLE home_care_action_summaries (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    booking_id UUID NOT NULL,
    healthcare_provider_id UUID NOT NULL,
    blood_pressure VARCHAR(20) NOT NULL,
    heart_rate_bpm SMALLINT NOT NULL CHECK (heart_rate_bpm > 0 AND heart_rate_bpm <= 300),
    temperature_celsius NUMERIC(4, 1) NOT NULL CHECK (temperature_celsius >= 30.0 AND temperature_celsius <= 45.0),
    oxygen_saturation SMALLINT CHECK (oxygen_saturation IS NULL OR (oxygen_saturation >= 0 AND oxygen_saturation <= 100)),
    clinical_notes TEXT NOT NULL,
    recommendations TEXT,
    recorded_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT fk_action_summaries_booking FOREIGN KEY (booking_id) REFERENCES home_care_bookings (id) ON DELETE CASCADE
);

CREATE TABLE booking_users (
    id UUID PRIMARY KEY,
    role user_role_enum NOT NULL,
    is_active BOOLEAN NOT NULL,
    full_name VARCHAR(100) NOT NULL,
    email VARCHAR(100) NOT NULL,
    phone_number VARCHAR(20) NOT NULL,
    version BIGINT NOT NULL DEFAULT 0
);

CREATE TABLE booking_providers (
    id UUID PRIMARY KEY,
    user_id UUID NOT NULL,
    is_verified BOOLEAN NOT NULL,
    specialization VARCHAR(50) NOT NULL,
    str_number VARCHAR(50) NOT NULL,
    hourly_rate NUMERIC(12, 2) NOT NULL,
    bio TEXT,
    rating NUMERIC(3, 2) NOT NULL,
    total_reviews INTEGER NOT NULL,
    version BIGINT NOT NULL DEFAULT 0
);

CREATE INDEX idx_bookings_patient ON home_care_bookings (patient_id);
CREATE INDEX idx_bookings_provider ON home_care_bookings (healthcare_provider_id);
CREATE INDEX idx_bookings_service ON home_care_bookings (service_id);
CREATE INDEX idx_bookings_status ON home_care_bookings (status);
CREATE INDEX idx_services_active ON service_catalogs (id, category) WHERE is_active = TRUE;
CREATE INDEX idx_bookings_patient_status_created ON home_care_bookings (patient_id, status, created_at DESC);
CREATE INDEX idx_bookings_provider_status ON home_care_bookings (healthcare_provider_id, status);
CREATE UNIQUE INDEX idx_action_summaries_booking
    ON home_care_action_summaries (booking_id);
CREATE INDEX idx_action_summaries_provider
    ON home_care_action_summaries (healthcare_provider_id);
CREATE INDEX idx_provider_services_service
    ON provider_services (service_id);
CREATE INDEX idx_booking_providers_user ON booking_providers (user_id);

CREATE TRIGGER trg_service_catalogs_updated_at
BEFORE UPDATE ON service_catalogs
FOR EACH ROW EXECUTE FUNCTION update_timestamp_column();

CREATE TRIGGER trg_home_care_bookings_updated_at
BEFORE UPDATE ON home_care_bookings
FOR EACH ROW EXECUTE FUNCTION update_timestamp_column();

CREATE TRIGGER trg_home_care_action_summaries_updated_at
BEFORE UPDATE ON home_care_action_summaries
FOR EACH ROW EXECUTE FUNCTION update_timestamp_column();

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
