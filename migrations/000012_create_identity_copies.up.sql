CREATE TABLE booking_users (
    id UUID PRIMARY KEY,
    role user_role_enum NOT NULL,
    is_active BOOLEAN NOT NULL,
    full_name VARCHAR(100) NOT NULL,
    email VARCHAR(100) NOT NULL,
    phone_number VARCHAR(20) NOT NULL,
    version BIGINT NOT NULL DEFAULT 0
);

CREATE TABLE consultation_users (LIKE booking_users INCLUDING ALL);
CREATE TABLE ambulance_users (LIKE booking_users INCLUDING ALL);

CREATE TABLE booking_providers (
    id UUID PRIMARY KEY,
    user_id UUID NOT NULL,
    is_verified BOOLEAN NOT NULL,
    specialization VARCHAR(50) NOT NULL,
    str_number VARCHAR(50) NOT NULL,
    hourly_rate NUMERIC(12, 2) NOT NULL,
    bio TEXT,
    rating NUMERIC(3, 2) NOT NULL,
    total_reviews INTEGER NOT NULL,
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

CREATE INDEX idx_booking_providers_user ON booking_providers (user_id);
CREATE INDEX idx_consultation_providers_user ON consultation_providers (user_id);

LOCK TABLE users, healthcare_providers, uploaded_files IN EXCLUSIVE MODE;

DO $$
DECLARE
    baseline_version BIGINT;
BEGIN
    SELECT CASE WHEN is_called THEN last_value ELSE 0 END INTO baseline_version FROM outbox_seq_seq;

    INSERT INTO booking_users (id, role, is_active, full_name, email, phone_number, version)
    SELECT id, role, is_active, full_name, email, phone_number, baseline_version FROM users;
    INSERT INTO consultation_users SELECT * FROM booking_users;
    INSERT INTO ambulance_users SELECT * FROM booking_users;

    INSERT INTO booking_providers (id, user_id, is_verified, specialization, str_number, hourly_rate, bio, rating, total_reviews, version)
    SELECT id, user_id, is_verified, specialization, str_number, hourly_rate, bio, rating, total_reviews, baseline_version FROM healthcare_providers;
    INSERT INTO consultation_providers (id, user_id, is_verified, hourly_rate, version)
    SELECT id, user_id, is_verified, hourly_rate, version FROM booking_providers;

    INSERT INTO consultation_files (id, uploader_id, version)
    SELECT id, uploader_id, baseline_version FROM uploaded_files;
END $$;
