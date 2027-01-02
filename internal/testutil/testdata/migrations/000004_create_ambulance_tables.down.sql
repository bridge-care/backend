DROP TRIGGER IF EXISTS trg_ambulance_requests_updated_at ON ambulance_requests;
DROP TRIGGER IF EXISTS trg_ambulance_fleets_updated_at ON ambulance_fleets;

DROP TABLE IF EXISTS ambulance_requests;
DROP TABLE IF EXISTS ambulance_telemetry_locations;
DROP TABLE IF EXISTS ambulance_fleets;
