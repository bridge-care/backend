CREATE TABLE ambulance_fleets (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    vehicle_plate_number VARCHAR(32) NOT NULL,
    model_name VARCHAR(128) NOT NULL,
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
    CONSTRAINT uq_ambulance_driver UNIQUE (driver_id),
    CONSTRAINT fk_ambulance_driver FOREIGN KEY (driver_id) REFERENCES users (id)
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
    request_code VARCHAR(64) NOT NULL,
    patient_id UUID NOT NULL,
    assigned_fleet_id UUID,
    pickup_address TEXT NOT NULL,
    pickup_latitude NUMERIC(10, 7) NOT NULL,
    pickup_longitude NUMERIC(10, 7) NOT NULL,
    pickup_geom GEOMETRY(Point, 4326),
    destination_hospital_name VARCHAR(255),
    destination_latitude NUMERIC(10, 7),
    destination_longitude NUMERIC(10, 7),
    destination_geom GEOMETRY(Point, 4326),
    status ambulance_request_status_enum NOT NULL DEFAULT 'SEARCHING_FLEET',
    estimated_distance_km NUMERIC(8, 2),
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT uq_ambulance_request_code UNIQUE (request_code),
    CONSTRAINT fk_requests_patient FOREIGN KEY (patient_id) REFERENCES users (id),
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
