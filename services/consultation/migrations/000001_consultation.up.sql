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

CREATE TYPE consultation_status_enum AS ENUM (
    'PENDING_PAYMENT',
    'PAID_WAITING_DOCTOR',
    'ACTIVE',
    'CONSULTATION_ENDED',
    'SUMMARY_FILED',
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

CREATE TABLE consultations (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    consultation_code VARCHAR(30) NOT NULL,
    patient_id UUID NOT NULL,
    doctor_id UUID NOT NULL,
    scheduled_start TIMESTAMPTZ,
    actual_started_at TIMESTAMPTZ,
    actual_ended_at TIMESTAMPTZ,
    max_duration_seconds SMALLINT NOT NULL DEFAULT 1800,
    price NUMERIC(12, 2) NOT NULL,
    status consultation_status_enum NOT NULL DEFAULT 'PENDING_PAYMENT',
    medical_summary TEXT,
    prescription_data JSONB,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    paid_at TIMESTAMPTZ,
    refund_reason VARCHAR(64),
    CONSTRAINT chk_consultations_price_positive CHECK (price > 0),
    CONSTRAINT uq_consultations_code UNIQUE (consultation_code)
);

CREATE TABLE consultation_messages (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    consultation_id UUID NOT NULL,
    sender_id UUID NOT NULL,
    message_type VARCHAR(20) NOT NULL DEFAULT 'TEXT',
    content TEXT NOT NULL,
    payload JSONB,
    sent_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT fk_messages_consultation FOREIGN KEY (consultation_id) REFERENCES consultations (id) ON DELETE CASCADE
);

CREATE TABLE doctor_schedules (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    doctor_id UUID NOT NULL,
    day_of_week SMALLINT NOT NULL CHECK (day_of_week BETWEEN 0 AND 6),
    start_time TIME NOT NULL,
    end_time TIME NOT NULL CHECK (end_time > start_time),
    max_quota SMALLINT NOT NULL DEFAULT 10 CHECK (max_quota > 0),
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT uq_doctor_schedule_window UNIQUE (doctor_id, day_of_week, start_time)
);

CREATE TABLE consultation_users (
    id UUID PRIMARY KEY,
    role user_role_enum NOT NULL,
    is_active BOOLEAN NOT NULL,
    full_name VARCHAR(100) NOT NULL,
    email VARCHAR(100) NOT NULL,
    phone_number VARCHAR(20) NOT NULL,
    version BIGINT NOT NULL DEFAULT 0
);

CREATE TABLE consultation_providers (
    id UUID PRIMARY KEY,
    user_id UUID NOT NULL,
    is_verified BOOLEAN NOT NULL,
    hourly_rate NUMERIC(12, 2) NOT NULL,
    version BIGINT NOT NULL DEFAULT 0
);

CREATE TABLE consultation_files (
    id UUID PRIMARY KEY,
    uploader_id UUID NOT NULL,
    version BIGINT NOT NULL DEFAULT 0
);

CREATE INDEX idx_consultation_providers_user ON consultation_providers (user_id);

CREATE INDEX idx_consultations_patient ON consultations (patient_id);

CREATE INDEX idx_consultations_doctor ON consultations (doctor_id);

CREATE INDEX idx_consultations_status ON consultations (status);

CREATE INDEX idx_consultation_messages_lookup ON consultation_messages (consultation_id, sent_at ASC);

CREATE INDEX IF NOT EXISTS idx_consultations_patient_status ON consultations (patient_id, status, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_consultations_doctor_status ON consultations (doctor_id, status, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_messages_consultation_cursor ON consultation_messages (consultation_id, sent_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_doctor_schedules_doctor
    ON doctor_schedules (doctor_id, is_active, day_of_week);

CREATE INDEX IF NOT EXISTS idx_consultation_messages_sender
    ON consultation_messages (sender_id);

CREATE TRIGGER trg_consultations_updated_at
BEFORE UPDATE ON consultations
FOR EACH ROW EXECUTE FUNCTION update_timestamp_column();

CREATE TRIGGER trg_doctor_schedules_updated_at
BEFORE UPDATE ON doctor_schedules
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
