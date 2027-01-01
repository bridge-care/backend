DROP TABLE IF EXISTS dead_events, inbox, outbox, identity_attachment_grants, uploaded_files, healthcare_providers, user_profiles, users;
DROP FUNCTION IF EXISTS update_timestamp_column();
DROP TYPE IF EXISTS gender_enum, user_role_enum;
DROP EXTENSION IF EXISTS "uuid-ossp";
