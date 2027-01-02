CREATE EXTENSION IF NOT EXISTS "uuid-ossp";
CREATE EXTENSION IF NOT EXISTS "btree_gist";
CREATE EXTENSION IF NOT EXISTS "postgis";

CREATE TYPE user_role_enum AS ENUM (
    'PATIENT',
    'DOCTOR',
    'NURSE',
    'PHYSIOTHERAPIST',
    'AMBULANCE_DRIVER',
    'DISPATCHER',
    'ADMIN'
);

CREATE TYPE gender_enum AS ENUM (
    'MALE',
    'FEMALE'
);

CREATE TYPE booking_status_enum AS ENUM (
    'CREATED',
    'PENDING_PAYMENT',
    'CONFIRMED',
    'IN_TRANSIT',
    'IN_SERVICE',
    'COMPLETED',
    'CANCELLED',
    'EXPIRED',
    'REQUIRES_REFUND'
);

CREATE TYPE consultation_status_enum AS ENUM (
    'PENDING_PAYMENT',
    'PAID_WAITING_DOCTOR',
    'ACTIVE',
    'CONSULTATION_ENDED',
    'SUMMARY_FILED',
    'CANCELLED',
    'EXPIRED'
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
    'NO_FLEET_AVAILABLE'
);

CREATE TYPE ambulance_operational_status_enum AS ENUM (
    'AVAILABLE',
    'ASSIGNED',
    'MAINTENANCE',
    'OFF_DUTY'
);

CREATE TYPE payment_gateway_status_enum AS ENUM (
    'PENDING',
    'SETTLEMENT',
    'CAPTURE',
    'DENY',
    'CANCEL',
    'EXPIRE',
    'REFUND',
    'CHARGEBACK'
);

CREATE TYPE ledger_entry_type_enum AS ENUM (
    'DEBIT',
    'CREDIT'
);

CREATE OR REPLACE FUNCTION update_timestamp_column()
RETURNS TRIGGER AS $$
BEGIN
    NEW.updated_at = CURRENT_TIMESTAMP;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
