DROP TABLE dead_events, inbox, outbox;
DROP TABLE home_care_action_summaries, home_care_bookings, provider_services, service_catalogs, booking_users, booking_providers;
DROP FUNCTION update_timestamp_column();
DROP TYPE booking_status_enum, user_role_enum;
DROP EXTENSION btree_gist, "uuid-ossp";
