DROP TRIGGER IF EXISTS trg_ambulance_coverage_areas_updated_at ON ambulance_coverage_areas;
DROP TRIGGER IF EXISTS trg_doctor_schedules_updated_at ON doctor_schedules;
DROP TRIGGER IF EXISTS trg_home_care_action_summaries_updated_at ON home_care_action_summaries;

DROP INDEX IF EXISTS idx_financial_ledger_payment;
DROP INDEX IF EXISTS idx_payments_ambulance_request;
DROP INDEX IF EXISTS idx_payments_consultation;
DROP INDEX IF EXISTS idx_payments_booking;
DROP INDEX IF EXISTS idx_ambulance_requests_fleet;
DROP INDEX IF EXISTS idx_ambulance_requests_patient;
DROP INDEX IF EXISTS idx_consultation_messages_sender;
DROP INDEX IF EXISTS idx_provider_services_service;
DROP INDEX IF EXISTS idx_ambulance_coverage_boundary;
DROP INDEX IF EXISTS idx_doctor_schedules_doctor;
DROP INDEX IF EXISTS idx_action_summaries_provider;
DROP INDEX IF EXISTS idx_action_summaries_booking;

DROP TABLE IF EXISTS ambulance_coverage_areas;
DROP TABLE IF EXISTS doctor_schedules;
DROP TABLE IF EXISTS home_care_action_summaries;

ALTER TABLE financial_ledger_entries
    ALTER COLUMN reason_code TYPE VARCHAR(30) USING LEFT(reason_code, 30)::VARCHAR(30);

ALTER TABLE ambulance_requests
    DROP COLUMN IF EXISTS total_fare;

ALTER TABLE healthcare_providers
    DROP COLUMN IF EXISTS rejection_reason,
    DROP COLUMN IF EXISTS verified_at,
    DROP COLUMN IF EXISTS verification_status,
    DROP COLUMN IF EXISTS total_reviews,
    DROP COLUMN IF EXISTS rating,
    DROP COLUMN IF EXISTS bio,
    DROP COLUMN IF EXISTS sip_document_url,
    DROP COLUMN IF EXISTS str_document_url;

ALTER TABLE user_profiles
    DROP COLUMN IF EXISTS chronic_conditions,
    DROP COLUMN IF EXISTS allergies,
    DROP COLUMN IF EXISTS blood_type;
