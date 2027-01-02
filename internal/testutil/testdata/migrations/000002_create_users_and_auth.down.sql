DROP TRIGGER IF EXISTS trg_service_catalogs_updated_at ON service_catalogs;
DROP TRIGGER IF EXISTS trg_healthcare_providers_updated_at ON healthcare_providers;
DROP TRIGGER IF EXISTS trg_user_profiles_updated_at ON user_profiles;
DROP TRIGGER IF EXISTS trg_users_updated_at ON users;

DROP TABLE IF EXISTS provider_services;
DROP TABLE IF EXISTS service_catalogs;
DROP TABLE IF EXISTS healthcare_providers;
DROP TABLE IF EXISTS user_profiles;
DROP TABLE IF EXISTS users;
