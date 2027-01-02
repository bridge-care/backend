CREATE TABLE home_care_bookings (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    booking_code VARCHAR(64) NOT NULL,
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
    CONSTRAINT uq_bookings_code UNIQUE (booking_code),
    CONSTRAINT fk_bookings_patient FOREIGN KEY (patient_id) REFERENCES users (id),
    CONSTRAINT fk_bookings_provider FOREIGN KEY (healthcare_provider_id) REFERENCES healthcare_providers (id),
    CONSTRAINT fk_bookings_service FOREIGN KEY (service_id) REFERENCES service_catalogs (id),
    CONSTRAINT exclude_provider_overlapping_confirmed_bookings EXCLUDE USING gist (
        healthcare_provider_id WITH =,
        booking_period WITH &&
    ) WHERE (status IN ('CONFIRMED', 'IN_TRANSIT', 'IN_SERVICE'))
);

CREATE TABLE consultations (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    consultation_code VARCHAR(64) NOT NULL,
    patient_id UUID NOT NULL,
    doctor_id UUID NOT NULL,
    scheduled_start TIMESTAMPTZ,
    actual_started_at TIMESTAMPTZ,
    actual_ended_at TIMESTAMPTZ,
    max_duration_seconds INT NOT NULL DEFAULT 1800,
    price NUMERIC(12, 2) NOT NULL,
    status consultation_status_enum NOT NULL DEFAULT 'PENDING_PAYMENT',
    medical_summary TEXT,
    prescription_data JSONB,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT uq_consultations_code UNIQUE (consultation_code),
    CONSTRAINT fk_consultations_patient FOREIGN KEY (patient_id) REFERENCES users (id),
    CONSTRAINT fk_consultations_doctor FOREIGN KEY (doctor_id) REFERENCES healthcare_providers (id)
);

CREATE TABLE consultation_messages (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    consultation_id UUID NOT NULL,
    sender_id UUID NOT NULL,
    message_type VARCHAR(32) NOT NULL DEFAULT 'TEXT',
    content TEXT NOT NULL,
    payload JSONB,
    sent_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT fk_messages_consultation FOREIGN KEY (consultation_id) REFERENCES consultations (id) ON DELETE CASCADE,
    CONSTRAINT fk_messages_sender FOREIGN KEY (sender_id) REFERENCES users (id)
);

CREATE INDEX idx_bookings_patient ON home_care_bookings (patient_id);
CREATE INDEX idx_bookings_provider ON home_care_bookings (healthcare_provider_id);
CREATE INDEX idx_bookings_service ON home_care_bookings (service_id);
CREATE INDEX idx_bookings_status ON home_care_bookings (status);
CREATE INDEX idx_consultations_patient ON consultations (patient_id);
CREATE INDEX idx_consultations_doctor ON consultations (doctor_id);
CREATE INDEX idx_consultations_status ON consultations (status);
CREATE INDEX idx_consultation_messages_lookup ON consultation_messages (consultation_id, sent_at ASC);

CREATE TRIGGER trg_home_care_bookings_updated_at
BEFORE UPDATE ON home_care_bookings
FOR EACH ROW EXECUTE FUNCTION update_timestamp_column();

CREATE TRIGGER trg_consultations_updated_at
BEFORE UPDATE ON consultations
FOR EACH ROW EXECUTE FUNCTION update_timestamp_column();
