ALTER TYPE booking_status_enum ADD VALUE IF NOT EXISTS 'REFUNDED';
ALTER TYPE consultation_status_enum ADD VALUE IF NOT EXISTS 'REQUIRES_REFUND';
ALTER TYPE consultation_status_enum ADD VALUE IF NOT EXISTS 'REFUNDED';
ALTER TYPE ambulance_operational_status_enum ADD VALUE IF NOT EXISTS 'DISPATCHED';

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

UPDATE healthcare_providers
SET verification_status = 'VERIFIED',
    verified_at = COALESCE(verified_at, CURRENT_TIMESTAMP)
WHERE is_verified = TRUE
  AND verification_status = 'PENDING';

ALTER TABLE ambulance_requests
    ADD COLUMN IF NOT EXISTS total_fare NUMERIC(12, 2) NOT NULL DEFAULT 0.00 CHECK (total_fare >= 0);

ALTER TABLE financial_ledger_entries
    ALTER COLUMN reason_code TYPE VARCHAR(50);

CREATE TABLE IF NOT EXISTS home_care_action_summaries (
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
    CONSTRAINT fk_action_summaries_booking FOREIGN KEY (booking_id) REFERENCES home_care_bookings (id) ON DELETE CASCADE,
    CONSTRAINT fk_action_summaries_provider FOREIGN KEY (healthcare_provider_id) REFERENCES healthcare_providers (id)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_action_summaries_booking
    ON home_care_action_summaries (booking_id);

CREATE INDEX IF NOT EXISTS idx_action_summaries_provider
    ON home_care_action_summaries (healthcare_provider_id);

CREATE TABLE IF NOT EXISTS doctor_schedules (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    doctor_id UUID NOT NULL,
    day_of_week SMALLINT NOT NULL CHECK (day_of_week BETWEEN 0 AND 6),
    start_time TIME NOT NULL,
    end_time TIME NOT NULL CHECK (end_time > start_time),
    max_quota SMALLINT NOT NULL DEFAULT 10 CHECK (max_quota > 0),
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT uq_doctor_schedule_window UNIQUE (doctor_id, day_of_week, start_time),
    CONSTRAINT fk_doctor_schedules_doctor FOREIGN KEY (doctor_id) REFERENCES healthcare_providers (id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_doctor_schedules_doctor
    ON doctor_schedules (doctor_id, is_active, day_of_week);

CREATE TABLE IF NOT EXISTS ambulance_coverage_areas (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    area_code VARCHAR(30) NOT NULL,
    area_name VARCHAR(100) NOT NULL,
    boundary GEOMETRY(Polygon, 4326) NOT NULL,
    base_fare NUMERIC(12, 2) NOT NULL CHECK (base_fare >= 0),
    per_km_fare NUMERIC(12, 2) NOT NULL CHECK (per_km_fare >= 0),
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT uq_ambulance_coverage_code UNIQUE (area_code)
);

CREATE INDEX IF NOT EXISTS idx_ambulance_coverage_boundary
    ON ambulance_coverage_areas USING GIST (boundary);

CREATE INDEX IF NOT EXISTS idx_provider_services_service
    ON provider_services (service_id);

CREATE INDEX IF NOT EXISTS idx_consultation_messages_sender
    ON consultation_messages (sender_id);

CREATE INDEX IF NOT EXISTS idx_ambulance_requests_patient
    ON ambulance_requests (patient_id);

CREATE INDEX IF NOT EXISTS idx_ambulance_requests_fleet
    ON ambulance_requests (assigned_fleet_id);

CREATE INDEX IF NOT EXISTS idx_payments_booking
    ON payments (booking_id);

CREATE INDEX IF NOT EXISTS idx_payments_consultation
    ON payments (consultation_id);

CREATE INDEX IF NOT EXISTS idx_payments_ambulance_request
    ON payments (ambulance_request_id);

CREATE INDEX IF NOT EXISTS idx_financial_ledger_payment
    ON financial_ledger_entries (payment_id);

CREATE TRIGGER trg_home_care_action_summaries_updated_at
BEFORE UPDATE ON home_care_action_summaries
FOR EACH ROW EXECUTE FUNCTION update_timestamp_column();

CREATE TRIGGER trg_doctor_schedules_updated_at
BEFORE UPDATE ON doctor_schedules
FOR EACH ROW EXECUTE FUNCTION update_timestamp_column();

CREATE TRIGGER trg_ambulance_coverage_areas_updated_at
BEFORE UPDATE ON ambulance_coverage_areas
FOR EACH ROW EXECUTE FUNCTION update_timestamp_column();
