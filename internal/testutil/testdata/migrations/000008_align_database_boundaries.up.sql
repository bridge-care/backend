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

ALTER TABLE service_catalogs ALTER COLUMN service_name TYPE VARCHAR(100);
ALTER TABLE service_catalogs ALTER COLUMN category TYPE VARCHAR(50);

CREATE INDEX IF NOT EXISTS idx_services_active ON service_catalogs (id, category) WHERE is_active = TRUE;

ALTER TABLE home_care_bookings ALTER COLUMN booking_code TYPE VARCHAR(30);

CREATE INDEX IF NOT EXISTS idx_bookings_patient_status_created ON home_care_bookings (patient_id, status, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_bookings_provider_status ON home_care_bookings (healthcare_provider_id, status);

ALTER TABLE consultations ALTER COLUMN consultation_code TYPE VARCHAR(30);
ALTER TABLE consultations ALTER COLUMN max_duration_seconds TYPE SMALLINT;

CREATE INDEX IF NOT EXISTS idx_consultations_patient_status ON consultations (patient_id, status, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_consultations_doctor_status ON consultations (doctor_id, status, created_at DESC);

ALTER TABLE consultation_messages ALTER COLUMN message_type TYPE VARCHAR(20);

CREATE INDEX IF NOT EXISTS idx_messages_consultation_cursor ON consultation_messages (consultation_id, sent_at DESC, id DESC);

ALTER TABLE ambulance_fleets ALTER COLUMN vehicle_plate_number TYPE VARCHAR(20);
ALTER TABLE ambulance_fleets ALTER COLUMN model_name TYPE VARCHAR(100);

CREATE INDEX IF NOT EXISTS idx_ambulance_fleets_available ON ambulance_fleets (id) WHERE operational_status = 'AVAILABLE' AND is_active = TRUE;

ALTER TABLE ambulance_requests ALTER COLUMN request_code TYPE VARCHAR(30);
ALTER TABLE ambulance_requests ALTER COLUMN destination_hospital_name TYPE VARCHAR(120);

CREATE INDEX IF NOT EXISTS idx_requests_searching ON ambulance_requests (id, created_at DESC) WHERE status = 'SEARCHING_FLEET';

ALTER TABLE payments ALTER COLUMN order_id TYPE VARCHAR(50);
ALTER TABLE payments ALTER COLUMN payment_token TYPE VARCHAR(128);
ALTER TABLE payments ALTER COLUMN currency TYPE CHAR(3);

CREATE INDEX IF NOT EXISTS idx_payments_order_status ON payments (order_id, transaction_status);

ALTER TABLE payment_webhook_events ALTER COLUMN order_id TYPE VARCHAR(50);
ALTER TABLE payment_webhook_events ALTER COLUMN transaction_status TYPE VARCHAR(30);

ALTER TABLE financial_ledger_entries ALTER COLUMN order_id TYPE VARCHAR(50);
ALTER TABLE financial_ledger_entries ALTER COLUMN reason_code TYPE VARCHAR(30);

CREATE INDEX IF NOT EXISTS idx_ledger_order_cursor ON financial_ledger_entries (order_id, created_at DESC, id DESC);

ALTER TABLE audit_logs ALTER COLUMN actor_name TYPE VARCHAR(100);
ALTER TABLE audit_logs ALTER COLUMN user_role TYPE VARCHAR(30);
ALTER TABLE audit_logs ALTER COLUMN action TYPE VARCHAR(30);
ALTER TABLE audit_logs ALTER COLUMN entity_type TYPE VARCHAR(30);
ALTER TABLE audit_logs ALTER COLUMN entity_id TYPE VARCHAR(64);
ALTER TABLE audit_logs ALTER COLUMN ip_address TYPE VARCHAR(45);

CREATE INDEX IF NOT EXISTS idx_audit_logs_cursor ON audit_logs (created_at DESC, id DESC);

ALTER TABLE notification_logs ALTER COLUMN channel TYPE VARCHAR(10);
ALTER TABLE notification_logs ALTER COLUMN recipient TYPE VARCHAR(120);
ALTER TABLE notification_logs ALTER COLUMN title TYPE VARCHAR(150);
ALTER TABLE notification_logs ALTER COLUMN status TYPE VARCHAR(20);

CREATE INDEX IF NOT EXISTS idx_notification_logs_cursor ON notification_logs (sent_at DESC, id DESC);

ALTER TABLE device_tokens ALTER COLUMN device_type TYPE VARCHAR(10);
