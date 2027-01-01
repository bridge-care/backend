DROP TABLE dead_events, inbox, outbox;
DROP TABLE consultation_messages, doctor_schedules, consultations, consultation_files, consultation_providers, consultation_users;
DROP FUNCTION update_timestamp_column();
DROP TYPE consultation_status_enum, user_role_enum;
DROP EXTENSION "uuid-ossp";
