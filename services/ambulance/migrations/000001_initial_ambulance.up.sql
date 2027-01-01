CREATE EXTENSION IF NOT EXISTS "uuid-ossp";
CREATE EXTENSION IF NOT EXISTS postgis;

CREATE TYPE user_role_enum AS ENUM (
    'PATIENT',
    'DOCTOR',
    'NURSE',
    'PHYSIOTHERAPIST',
    'AMBULANCE_DRIVER',
    'DISPATCHER',
    'ADMIN'
);

CREATE TYPE ambulance_request_status_enum AS ENUM (
    'SEARCHING_FLEET',
    'FLEET_ASSIGNED',
    'EN_ROUTE_PICKUP',
    'ON_SCENE',
    'EN_ROUTE_HOSPITAL',
    'ARRIVED_HOSPITAL',
    'COMPLETED',
    'CANCELLED',
    'NO_FLEET_AVAILABLE',
    'REQUIRES_REFUND',
    'REFUNDED'
);

CREATE TYPE ambulance_operational_status_enum AS ENUM (
    'AVAILABLE',
    'ASSIGNED',
    'MAINTENANCE',
    'OFF_DUTY',
    'DISPATCHED'
);

CREATE OR REPLACE FUNCTION update_timestamp_column()
RETURNS TRIGGER AS $$
BEGIN
    NEW.updated_at = CURRENT_TIMESTAMP;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TABLE ambulance_users (
    id UUID PRIMARY KEY,
    role user_role_enum NOT NULL,
    is_active BOOLEAN NOT NULL,
    full_name VARCHAR(100) NOT NULL,
    email VARCHAR(100) NOT NULL,
    phone_number VARCHAR(20) NOT NULL,
    version BIGINT NOT NULL DEFAULT 0
);

CREATE TABLE ambulance_fleets (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    vehicle_plate_number VARCHAR(20) NOT NULL,
    model_name VARCHAR(100) NOT NULL,
    driver_id UUID NOT NULL,
    operational_status ambulance_operational_status_enum NOT NULL DEFAULT 'OFF_DUTY',
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    current_location GEOMETRY(Point, 4326),
    latitude NUMERIC(10, 7),
    longitude NUMERIC(10, 7),
    last_location_updated_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT uq_ambulance_plate UNIQUE (vehicle_plate_number),
    CONSTRAINT uq_ambulance_driver UNIQUE (driver_id)
);

CREATE TABLE ambulance_telemetry_locations (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    fleet_id UUID NOT NULL,
    location GEOMETRY(Point, 4326) NOT NULL,
    latitude NUMERIC(10, 7) NOT NULL,
    longitude NUMERIC(10, 7) NOT NULL,
    recorded_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT fk_telemetry_fleet FOREIGN KEY (fleet_id) REFERENCES ambulance_fleets (id) ON DELETE CASCADE
);

CREATE TABLE ambulance_requests (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    request_code VARCHAR(30) NOT NULL,
    patient_id UUID NOT NULL,
    assigned_fleet_id UUID,
    pickup_address TEXT NOT NULL,
    pickup_latitude NUMERIC(10, 7) NOT NULL,
    pickup_longitude NUMERIC(10, 7) NOT NULL,
    pickup_geom GEOMETRY(Point, 4326),
    destination_hospital_name VARCHAR(120),
    destination_latitude NUMERIC(10, 7),
    destination_longitude NUMERIC(10, 7),
    destination_geom GEOMETRY(Point, 4326),
    status ambulance_request_status_enum NOT NULL DEFAULT 'SEARCHING_FLEET',
    estimated_distance_km NUMERIC(8, 2),
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT uq_ambulance_request_code UNIQUE (request_code),
    CONSTRAINT fk_requests_fleet FOREIGN KEY (assigned_fleet_id) REFERENCES ambulance_fleets (id)
);

CREATE INDEX idx_ambulance_fleets_status ON ambulance_fleets (operational_status, is_active);
CREATE INDEX idx_ambulance_fleets_spatial ON ambulance_fleets USING GIST (current_location);
CREATE INDEX idx_telemetry_fleet_time ON ambulance_telemetry_locations (fleet_id, recorded_at DESC);
CREATE INDEX idx_telemetry_spatial ON ambulance_telemetry_locations USING GIST (location);
CREATE INDEX idx_ambulance_requests_status ON ambulance_requests (status);

CREATE TRIGGER trg_ambulance_fleets_updated_at
BEFORE UPDATE ON ambulance_fleets
FOR EACH ROW EXECUTE FUNCTION update_timestamp_column();

CREATE TRIGGER trg_ambulance_requests_updated_at
BEFORE UPDATE ON ambulance_requests
FOR EACH ROW EXECUTE FUNCTION update_timestamp_column();

ALTER TABLE ambulance_requests
    ADD COLUMN IF NOT EXISTS total_fare NUMERIC(12, 2) NOT NULL DEFAULT 0.00 CHECK (total_fare >= 0);

ALTER TABLE ambulance_requests
    ADD COLUMN paid_at TIMESTAMPTZ,
    ADD COLUMN refund_reason VARCHAR(64),
    ADD COLUMN billing_status VARCHAR(8) NOT NULL DEFAULT 'NONE' CHECK (billing_status IN ('NONE', 'PENDING', 'ISSUED')),
    ADD COLUMN billing_attempts BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN billing_next_attempt_at TIMESTAMPTZ;

ALTER TABLE ambulance_requests ADD COLUMN billing_audited BOOLEAN NOT NULL DEFAULT FALSE;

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

CREATE INDEX IF NOT EXISTS idx_ambulance_fleets_available ON ambulance_fleets (id) WHERE operational_status = 'AVAILABLE' AND is_active = TRUE;

CREATE INDEX IF NOT EXISTS idx_requests_searching ON ambulance_requests (id, created_at DESC) WHERE status = 'SEARCHING_FLEET';

CREATE INDEX IF NOT EXISTS idx_ambulance_coverage_boundary
    ON ambulance_coverage_areas USING GIST (boundary);

CREATE INDEX IF NOT EXISTS idx_ambulance_requests_patient
    ON ambulance_requests (patient_id);

CREATE INDEX IF NOT EXISTS idx_ambulance_requests_fleet
    ON ambulance_requests (assigned_fleet_id);

CREATE TRIGGER trg_ambulance_coverage_areas_updated_at
BEFORE UPDATE ON ambulance_coverage_areas
FOR EACH ROW EXECUTE FUNCTION update_timestamp_column();

CREATE UNIQUE INDEX IF NOT EXISTS uq_ambulance_active_patient
    ON ambulance_requests (patient_id)
    WHERE status IN ('SEARCHING_FLEET', 'FLEET_ASSIGNED', 'EN_ROUTE_PICKUP', 'ON_SCENE', 'EN_ROUTE_HOSPITAL');

CREATE INDEX idx_ambulance_billing_due ON ambulance_requests (billing_next_attempt_at, id) WHERE billing_status = 'PENDING';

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

CREATE FUNCTION append_fleet_changed() RETURNS trigger LANGUAGE plpgsql AS $fn$
BEGIN
    IF TG_OP = 'UPDATE' AND OLD.operational_status IS NOT DISTINCT FROM NEW.operational_status
        AND OLD.is_active IS NOT DISTINCT FROM NEW.is_active THEN
        RETURN NEW;
    END IF;
    PERFORM pg_advisory_xact_lock(hashtextextended('ambulance:' || NEW.id::text, 0));
    INSERT INTO outbox (id, source, name, aggregate_id, payload)
    VALUES (gen_random_uuid(), 'ambulance', 'fleet_changed', NEW.id::text,
        jsonb_build_object('id', NEW.id, 'operational_status', NEW.operational_status, 'is_active', NEW.is_active));
    RETURN NEW;
END;
$fn$;
CREATE TRIGGER ambulance_fleet_changed AFTER INSERT OR UPDATE OF operational_status, is_active ON ambulance_fleets
FOR EACH ROW EXECUTE FUNCTION append_fleet_changed();
