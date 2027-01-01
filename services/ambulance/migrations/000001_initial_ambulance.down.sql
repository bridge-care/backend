DROP TABLE ambulance_requests, ambulance_telemetry_locations, ambulance_fleets, ambulance_coverage_areas, ambulance_users;
DROP TABLE dead_events, inbox, outbox;
DROP FUNCTION append_fleet_changed(), update_timestamp_column();
DROP TYPE ambulance_request_status_enum, ambulance_operational_status_enum, user_role_enum;
