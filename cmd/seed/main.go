package main

import (
	"context"
	"log"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"golang.org/x/crypto/bcrypt"

	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/database"
)

func main() {
	cfg := config.Load()
	ctx := context.Background()

	pool, err := database.NewPostgresPool(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Fatalf("failed to connect to database for seeding: %v", err)
	}
	defer pool.Close()

	if err := database.RunMigrations(ctx, pool, "migrations"); err != nil {
		log.Printf("notice: database migrations during seeding returned: %v", err)
	}

	log.Printf("running database seeder...")

	hashPassword := func(pwd string) string {
		h, _ := bcrypt.GenerateFromPassword([]byte(pwd), bcrypt.DefaultCost)
		return string(h)
	}

	now := time.Now()

	adminID := uuid.MustParse("10000000-0000-0000-0000-000000000001")
	doctorUserID := uuid.MustParse("20000000-0000-0000-0000-000000000002")
	doctorProviderID := uuid.MustParse("21000000-0000-0000-0000-000000000002")
	nurseUserID := uuid.MustParse("30000000-0000-0000-0000-000000000003")
	nurseProviderID := uuid.MustParse("31000000-0000-0000-0000-000000000003")
	driver1UserID := uuid.MustParse("40000000-0000-0000-0000-000000000004")
	fleet1ID := uuid.MustParse("41000000-0000-0000-0000-000000000004")
	driver2UserID := uuid.MustParse("50000000-0000-0000-0000-000000000005")
	fleet2ID := uuid.MustParse("51000000-0000-0000-0000-000000000005")
	patientID := uuid.MustParse("60000000-0000-0000-0000-000000000006")

	insertUser := `
		INSERT INTO users (id, email, password_hash, full_name, phone_number, role, is_active, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, true, $7, $7)
		ON CONFLICT (email) DO NOTHING
	`

	_, _ = pool.Exec(ctx, insertUser, adminID, "admin@bridgecare.id", hashPassword("Admin123!"), "Platform Administrator", "+6281100000001", "ADMIN", now)
	_, _ = pool.Exec(ctx, insertUser, doctorUserID, "doctor.handoko@bridgecare.id", hashPassword("Doctor123!"), "Dr. Handoko, Sp.PD", "+6281100000002", "DOCTOR", now)
	_, _ = pool.Exec(ctx, insertUser, nurseUserID, "nurse.ratna@bridgecare.id", hashPassword("Nurse123!"), "Ns. Ratna Sari, S.Kep", "+6281100000003", "NURSE", now)
	_, _ = pool.Exec(ctx, insertUser, driver1UserID, "driver.agus@bridgecare.id", hashPassword("Driver123!"), "Agus Santoso", "+6281100000004", "AMBULANCE_DRIVER", now)
	_, _ = pool.Exec(ctx, insertUser, driver2UserID, "driver.budi@bridgecare.id", hashPassword("Driver123!"), "Budi Pratama", "+6281100000005", "AMBULANCE_DRIVER", now)
	_, _ = pool.Exec(ctx, insertUser, patientID, "sarah.santoso@bridgecare.id", hashPassword("Patient123!"), "Sarah Santoso", "+6281100000006", "PATIENT", now)

	insertProfile := `
		INSERT INTO user_profiles (user_id, date_of_birth, gender, address_line, emergency_contact_name, emergency_contact_phone, created_at, updated_at)
		VALUES ($1, '1995-05-14', 'FEMALE', 'Jl. Sudirman Kav 21, Jakarta Selatan', 'Budi Santoso', '+6281199990001', $2, $2)
		ON CONFLICT (user_id) DO NOTHING
	`
	_, _ = pool.Exec(ctx, insertProfile, patientID, now)

	insertProvider := `
		INSERT INTO healthcare_providers (id, user_id, str_number, sip_number, specialization, hourly_rate, is_verified, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, true, $7, $7)
		ON CONFLICT (user_id) DO NOTHING
	`
	_, _ = pool.Exec(ctx, insertProvider, doctorProviderID, doctorUserID, "STR-DOC-001122", "SIP-DOC-001122", "Spesialis Penyakit Dalam", decimal.NewFromInt(150000), now)
	_, _ = pool.Exec(ctx, insertProvider, nurseProviderID, nurseUserID, "STR-NURSE-998877", "SIP-NURSE-998877", "Perawat Medis & Luka", decimal.NewFromInt(200000), now)

	insertFleet := `
		INSERT INTO ambulance_fleets (
			id, vehicle_plate_number, model_name, driver_id, operational_status,
			is_active, current_location, latitude, longitude, last_location_updated_at, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, 'AVAILABLE',
			true, ST_SetSRID(ST_MakePoint($6, $5), 4326), $5, $6, $7, $7, $7
		)
		ON CONFLICT (vehicle_plate_number) DO NOTHING
	`
	_, _ = pool.Exec(ctx, insertFleet, fleet1ID, "B 1122 EM", "Toyota HiAce Emergency Transport", driver1UserID, -6.195000, 106.839000, now)
	_, _ = pool.Exec(ctx, insertFleet, fleet2ID, "B 3344 EM", "Mercedes Sprinter Advanced ICU", driver2UserID, -6.210000, 106.815000, now)

	service1ID := uuid.MustParse("70000000-0000-0000-0000-000000000001")
	service2ID := uuid.MustParse("70000000-0000-0000-0000-000000000002")
	service3ID := uuid.MustParse("70000000-0000-0000-0000-000000000003")

	insertService := `
		INSERT INTO service_catalogs (id, service_name, category, description, base_rate, is_active, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, true, $6, $6)
		ON CONFLICT (service_name) DO NOTHING
	`
	_, _ = pool.Exec(ctx, insertService, service1ID, "Perawatan Luka Medis Pasca Operasi", "Nursing", "Perawatan luka steril dan penggantian perban di rumah", decimal.NewFromInt(180000), now)
	_, _ = pool.Exec(ctx, insertService, service2ID, "Kunjungan Dokter Umum ke Rumah", "General Medical", "Pemeriksaan medis umum dan evaluasi kesehatan berkala", decimal.NewFromInt(250000), now)
	_, _ = pool.Exec(ctx, insertService, service3ID, "Fisioterapi & Pemulihan Stroke", "Physiotherapy", "Sesi fisioterapi terpandu rehabilitasi fisik", decimal.NewFromInt(220000), now)

	insertProviderService := `
		INSERT INTO provider_services (provider_id, service_id, custom_rate, created_at)
		VALUES ($1, $2, NULL, $3)
		ON CONFLICT (provider_id, service_id) DO NOTHING
	`
	_, _ = pool.Exec(ctx, insertProviderService, nurseProviderID, service1ID, now)

	log.Printf("database seeding completed successfully")
}
