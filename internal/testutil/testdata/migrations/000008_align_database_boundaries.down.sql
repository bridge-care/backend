DROP INDEX IF EXISTS idx_users_email_auth;
DROP INDEX IF EXISTS idx_providers_verified;
DROP INDEX IF EXISTS idx_services_active;
DROP INDEX IF EXISTS idx_bookings_patient_status_created;
DROP INDEX IF EXISTS idx_bookings_provider_status;
DROP INDEX IF EXISTS idx_consultations_patient_status;
DROP INDEX IF EXISTS idx_consultations_doctor_status;
DROP INDEX IF EXISTS idx_messages_consultation_cursor;
DROP INDEX IF EXISTS idx_ambulance_fleets_available;
DROP INDEX IF EXISTS idx_requests_searching;
DROP INDEX IF EXISTS idx_payments_order_status;
DROP INDEX IF EXISTS idx_ledger_order_cursor;
DROP INDEX IF EXISTS idx_audit_logs_cursor;
DROP INDEX IF EXISTS idx_notification_logs_cursor;

ALTER TABLE users ALTER COLUMN email TYPE VARCHAR(255);
ALTER TABLE users ALTER COLUMN password_hash TYPE VARCHAR(255);
ALTER TABLE users ALTER COLUMN full_name TYPE VARCHAR(255);
ALTER TABLE users ALTER COLUMN phone_number TYPE VARCHAR(32);

ALTER TABLE user_profiles ALTER COLUMN emergency_contact_name TYPE VARCHAR(255);
ALTER TABLE user_profiles ALTER COLUMN emergency_contact_phone TYPE VARCHAR(32);

ALTER TABLE healthcare_providers ALTER COLUMN str_number TYPE VARCHAR(128);
ALTER TABLE healthcare_providers ALTER COLUMN sip_number TYPE VARCHAR(128);
ALTER TABLE healthcare_providers ALTER COLUMN specialization TYPE VARCHAR(128);

ALTER TABLE service_catalogs ALTER COLUMN service_name TYPE VARCHAR(128);
ALTER TABLE service_catalogs ALTER COLUMN category TYPE VARCHAR(64);

ALTER TABLE home_care_bookings ALTER COLUMN booking_code TYPE VARCHAR(64);

ALTER TABLE consultations ALTER COLUMN consultation_code TYPE VARCHAR(64);
ALTER TABLE consultations ALTER COLUMN max_duration_seconds TYPE INT;

ALTER TABLE consultation_messages ALTER COLUMN message_type TYPE VARCHAR(32);

ALTER TABLE ambulance_fleets ALTER COLUMN vehicle_plate_number TYPE VARCHAR(32);
ALTER TABLE ambulance_fleets ALTER COLUMN model_name TYPE VARCHAR(128);

ALTER TABLE ambulance_requests ALTER COLUMN request_code TYPE VARCHAR(64);
ALTER TABLE ambulance_requests ALTER COLUMN destination_hospital_name TYPE VARCHAR(255);

ALTER TABLE payments ALTER COLUMN order_id TYPE VARCHAR(128);
ALTER TABLE payments ALTER COLUMN payment_token TYPE VARCHAR(255);
ALTER TABLE payments ALTER COLUMN currency TYPE VARCHAR(8);

ALTER TABLE payment_webhook_events ALTER COLUMN order_id TYPE VARCHAR(128);
ALTER TABLE payment_webhook_events ALTER COLUMN transaction_status TYPE VARCHAR(64);

ALTER TABLE financial_ledger_entries ALTER COLUMN order_id TYPE VARCHAR(128);
ALTER TABLE financial_ledger_entries ALTER COLUMN reason_code TYPE VARCHAR(64);

ALTER TABLE audit_logs ALTER COLUMN actor_name TYPE VARCHAR(255);
ALTER TABLE audit_logs ALTER COLUMN user_role TYPE VARCHAR(64);
ALTER TABLE audit_logs ALTER COLUMN action TYPE VARCHAR(64);
ALTER TABLE audit_logs ALTER COLUMN entity_type TYPE VARCHAR(64);
ALTER TABLE audit_logs ALTER COLUMN entity_id TYPE VARCHAR(128);
ALTER TABLE audit_logs ALTER COLUMN ip_address TYPE VARCHAR(64);

ALTER TABLE notification_logs ALTER COLUMN channel TYPE VARCHAR(16);
ALTER TABLE notification_logs ALTER COLUMN recipient TYPE VARCHAR(255);
ALTER TABLE notification_logs ALTER COLUMN title TYPE VARCHAR(255);
ALTER TABLE notification_logs ALTER COLUMN status TYPE VARCHAR(32);

ALTER TABLE device_tokens ALTER COLUMN device_type TYPE VARCHAR(32);
