CREATE EXTENSION IF NOT EXISTS "uuid-ossp";

CREATE TYPE user_role_enum AS ENUM (
    'PATIENT',
    'DOCTOR',
    'NURSE',
    'PHYSIOTHERAPIST',
    'AMBULANCE_DRIVER',
    'DISPATCHER',
    'ADMIN'
);

CREATE TYPE gender_enum AS ENUM (
    'MALE',
    'FEMALE'
);

CREATE OR REPLACE FUNCTION update_timestamp_column()
RETURNS TRIGGER AS $$
BEGIN
    NEW.updated_at = CURRENT_TIMESTAMP;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TABLE users (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    email VARCHAR(255) NOT NULL,
    password_hash VARCHAR(255) NOT NULL,
    full_name VARCHAR(255) NOT NULL,
    phone_number VARCHAR(32) NOT NULL,
    role user_role_enum NOT NULL,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT uq_users_email UNIQUE (email),
    CONSTRAINT uq_users_phone UNIQUE (phone_number)
);

CREATE TABLE user_profiles (
    user_id UUID PRIMARY KEY,
    date_of_birth DATE,
    gender gender_enum,
    address_line TEXT,
    emergency_contact_name VARCHAR(255),
    emergency_contact_phone VARCHAR(32),
    medical_notes TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT fk_profiles_user FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE
);

CREATE TABLE healthcare_providers (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    user_id UUID NOT NULL,
    str_number VARCHAR(128) NOT NULL,
    sip_number VARCHAR(128),
    specialization VARCHAR(128) NOT NULL,
    hourly_rate NUMERIC(12, 2) NOT NULL,
    is_verified BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT uq_providers_user UNIQUE (user_id),
    CONSTRAINT uq_providers_str UNIQUE (str_number),
    CONSTRAINT fk_providers_user FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE
);

CREATE TRIGGER trg_users_updated_at
BEFORE UPDATE ON users
FOR EACH ROW EXECUTE FUNCTION update_timestamp_column();

CREATE TRIGGER trg_user_profiles_updated_at
BEFORE UPDATE ON user_profiles
FOR EACH ROW EXECUTE FUNCTION update_timestamp_column();

CREATE TRIGGER trg_healthcare_providers_updated_at
BEFORE UPDATE ON healthcare_providers
FOR EACH ROW EXECUTE FUNCTION update_timestamp_column();

ALTER TABLE users ALTER COLUMN email TYPE VARCHAR(100);
ALTER TABLE users ALTER COLUMN password_hash TYPE CHAR(60);
ALTER TABLE users ALTER COLUMN full_name TYPE VARCHAR(100);
ALTER TABLE users ALTER COLUMN phone_number TYPE VARCHAR(20);

CREATE UNIQUE INDEX IF NOT EXISTS idx_users_email_auth ON users (email) INCLUDE (id, password_hash, role, is_active);

ALTER TABLE user_profiles ALTER COLUMN emergency_contact_name TYPE VARCHAR(100);
ALTER TABLE user_profiles ALTER COLUMN emergency_contact_phone TYPE VARCHAR(20);

ALTER TABLE healthcare_providers ALTER COLUMN str_number TYPE VARCHAR(50);
ALTER TABLE healthcare_providers ALTER COLUMN sip_number TYPE VARCHAR(50);
ALTER TABLE healthcare_providers ALTER COLUMN specialization TYPE VARCHAR(50);

CREATE INDEX IF NOT EXISTS idx_providers_verified ON healthcare_providers (id, hourly_rate) WHERE is_verified = TRUE;

ALTER TABLE user_profiles
    ADD COLUMN IF NOT EXISTS blood_type VARCHAR(5),
    ADD COLUMN IF NOT EXISTS allergies TEXT,
    ADD COLUMN IF NOT EXISTS chronic_conditions TEXT;

ALTER TABLE healthcare_providers
    ADD COLUMN IF NOT EXISTS str_document_url VARCHAR(512),
    ADD COLUMN IF NOT EXISTS sip_document_url VARCHAR(512),
    ADD COLUMN IF NOT EXISTS bio TEXT,
    ADD COLUMN IF NOT EXISTS rating NUMERIC(3, 2) NOT NULL DEFAULT 0.00 CHECK (rating >= 0 AND rating <= 5.00),
    ADD COLUMN IF NOT EXISTS total_reviews INTEGER NOT NULL DEFAULT 0 CHECK (total_reviews >= 0),
    ADD COLUMN IF NOT EXISTS verification_status VARCHAR(20) NOT NULL DEFAULT 'PENDING' CHECK (verification_status IN ('PENDING', 'VERIFIED', 'REJECTED')),
    ADD COLUMN IF NOT EXISTS verified_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS rejection_reason TEXT;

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

ALTER TABLE healthcare_providers
    ADD CONSTRAINT chk_providers_hourly_rate_positive CHECK (hourly_rate > 0);

CREATE TABLE identity_attachment_grants (
    file_id UUID NOT NULL REFERENCES uploaded_files(id) ON DELETE CASCADE,
    consultation_id UUID NOT NULL,
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    is_doctor BOOLEAN NOT NULL,
    PRIMARY KEY (file_id, user_id, consultation_id, is_doctor)
);

CREATE INDEX idx_identity_attachment_grants_user ON identity_attachment_grants (user_id);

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
