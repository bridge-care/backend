package database

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
	"golang.org/x/crypto/bcrypt"
)

type seedIDs struct {
	adminID                   uuid.UUID
	doctorUserID              uuid.UUID
	doctorProviderID          uuid.UUID
	nurseUserID               uuid.UUID
	nurseProviderID           uuid.UUID
	unverifiedNurseUserID     uuid.UUID
	unverifiedNurseProviderID uuid.UUID
	physioUserID              uuid.UUID
	physioProviderID          uuid.UUID
	driver1UserID             uuid.UUID
	driver2UserID             uuid.UUID
	dispatcherUserID          uuid.UUID
	patientID                 uuid.UUID
	fleet1ID                  uuid.UUID
	fleet2ID                  uuid.UUID
	service1ID                uuid.UUID
	service2ID                uuid.UUID
	service3ID                uuid.UUID
}

func defaultSeedIDs() seedIDs {
	return seedIDs{
		adminID:                   uuid.MustParse("10000000-0000-0000-0000-000000000001"),
		doctorUserID:              uuid.MustParse("20000000-0000-0000-0000-000000000002"),
		doctorProviderID:          uuid.MustParse("21000000-0000-0000-0000-000000000002"),
		nurseUserID:               uuid.MustParse("30000000-0000-0000-0000-000000000003"),
		nurseProviderID:           uuid.MustParse("31000000-0000-0000-0000-000000000003"),
		unverifiedNurseUserID:     uuid.MustParse("30000000-0000-0000-0000-000000000033"),
		unverifiedNurseProviderID: uuid.MustParse("31000000-0000-0000-0000-000000000033"),
		physioUserID:              uuid.MustParse("35000000-0000-0000-0000-000000000035"),
		physioProviderID:          uuid.MustParse("36000000-0000-0000-0000-000000000035"),
		driver1UserID:             uuid.MustParse("40000000-0000-0000-0000-000000000004"),
		driver2UserID:             uuid.MustParse("50000000-0000-0000-0000-000000000005"),
		dispatcherUserID:          uuid.MustParse("55000000-0000-0000-0000-000000000055"),
		patientID:                 uuid.MustParse("60000000-0000-0000-0000-000000000006"),
		fleet1ID:                  uuid.MustParse("41000000-0000-0000-0000-000000000004"),
		fleet2ID:                  uuid.MustParse("51000000-0000-0000-0000-000000000005"),
		service1ID:                uuid.MustParse("70000000-0000-0000-0000-000000000001"),
		service2ID:                uuid.MustParse("70000000-0000-0000-0000-000000000002"),
		service3ID:                uuid.MustParse("70000000-0000-0000-0000-000000000003"),
	}
}

func SeedAll(ctx context.Context, pool *pgxpool.Pool) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin seed transaction error: %w", err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	ids := defaultSeedIDs()
	now := time.Now().UTC()

	if err := seedUsersAndProfile(ctx, tx, ids, now, nil); err != nil {
		return err
	}
	if err := seedProviders(ctx, tx, ids, now, nil); err != nil {
		return err
	}
	if err := CopyIdentityBaseline(ctx, tx); err != nil {
		return err
	}
	var referencesReady bool
	if err := tx.QueryRow(ctx, `SELECT
  (SELECT count(*) FROM booking_providers WHERE id IN ($1,$2,$3))=3
  AND EXISTS (SELECT 1 FROM consultation_providers WHERE id=$1)
  AND (SELECT count(*) FROM ambulance_users WHERE id IN ($4,$5))=2`, ids.doctorProviderID, ids.nurseProviderID, ids.physioProviderID, ids.driver1UserID, ids.driver2UserID).Scan(&referencesReady); err != nil {
		return fmt.Errorf("check seed identity references: %w", err)
	}
	if !referencesReady {
		return fmt.Errorf("seed identity references do not match expected IDs")
	}
	if err := seedServicesAndLinks(ctx, tx, ids, now); err != nil {
		return err
	}
	if err := seedDoctorSchedules(ctx, tx, ids, now); err != nil {
		return err
	}
	if err := seedAmbulanceResources(ctx, tx, ids, now); err != nil {
		return err
	}
	for _, query := range []string{
		`INSERT INTO reporting_providers (id,verification_status,version) SELECT id,verification_status,0 FROM healthcare_providers ON CONFLICT (id) DO NOTHING`,
		`INSERT INTO notification_users (id,email,is_active,version) SELECT id,email,is_active,0 FROM users ON CONFLICT (id) DO NOTHING`,
	} {
		if _, err := tx.Exec(ctx, query); err != nil {
			return err
		}
	}

	return tx.Commit(ctx)
}

var seedPasswordCache sync.Map

func hashSeedPassword(pwd string) (string, error) {
	if cached, found := seedPasswordCache.Load(pwd); found {
		if hash, ok := cached.(string); ok {
			return hash, nil
		}
	}
	hashed, err := bcrypt.GenerateFromPassword([]byte(pwd), bcrypt.DefaultCost)
	if err != nil {
		return "", fmt.Errorf("hash seed password error: %w", err)
	}
	hash := string(hashed)
	seedPasswordCache.Store(pwd, hash)
	return hash, nil
}

func resolveSeedPassword() (string, error) {
	if envPwd := strings.TrimSpace(os.Getenv("USER_DEFAULT_PASSWORD")); envPwd != "" {
		if len(envPwd) < 8 || len(envPwd) > 72 {
			return "", fmt.Errorf("USER_DEFAULT_PASSWORD must be 8-72 bytes")
		}
		return envPwd, nil
	}
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate ephemeral seed password error: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

func seedUsersAndProfile(ctx context.Context, tx pgx.Tx, ids seedIDs, now time.Time, publish SeedSnapshot) error {
	defaultPwd, err := resolveSeedPassword()
	if err != nil {
		return err
	}
	users := []struct {
		id    uuid.UUID
		email string
		name  string
		phone string
		role  string
	}{
		{ids.adminID, "admin@bridgecare.id", "Platform Administrator", "+6281100000001", "ADMIN"},
		{ids.doctorUserID, "doctor.handoko@bridgecare.id", "Dr. Handoko, Sp.PD", "+6281100000002", "DOCTOR"},
		{ids.nurseUserID, "nurse.ratna@bridgecare.id", "Ns. Ratna Sari, S.Kep", "+6281100000003", "NURSE"},
		{ids.unverifiedNurseUserID, "nurse.pending@bridgecare.id", "Ns. Sinta Dewi, S.Kep", "+6281100000033", "NURSE"},
		{ids.physioUserID, "physio.bambang@bridgecare.id", "Ftr. Bambang Wijaya, S.Ft", "+6281100000035", "PHYSIOTHERAPIST"},
		{ids.driver1UserID, "driver.agus@bridgecare.id", "Agus Santoso", "+6281100000004", "AMBULANCE_DRIVER"},
		{ids.driver2UserID, "driver.budi@bridgecare.id", "Budi Pratama", "+6281100000005", "AMBULANCE_DRIVER"},
		{ids.dispatcherUserID, "dispatcher.rina@bridgecare.id", "Rina Kartika", "+6281100000055", "DISPATCHER"},
		{ids.patientID, "sarah.santoso@bridgecare.id", "Sarah Santoso", "+6281100000006", "PATIENT"},
	}

	hash, err := hashSeedPassword(defaultPwd)
	if err != nil {
		return err
	}
	userSQL := `
		INSERT INTO users (id, email, password_hash, full_name, phone_number, role, is_active, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, true, $7, $7)
		ON CONFLICT (email) DO NOTHING
	`
	for _, u := range users {
		result, err := tx.Exec(ctx, userSQL, u.id, u.email, hash, u.name, u.phone, u.role, now)
		if err != nil {
			return fmt.Errorf("seed user %s error: %w", u.email, err)
		}
		if publish != nil && result.RowsAffected() > 0 {
			if err := publish(ctx, tx, u.id); err != nil {
				return err
			}
		}
	}

	profileSQL := `
		INSERT INTO user_profiles (
			user_id, date_of_birth, gender, address_line, emergency_contact_name, emergency_contact_phone,
			medical_notes, blood_type, allergies, chronic_conditions, created_at, updated_at
		) VALUES (
			$1, '1995-05-14', 'FEMALE', 'Jl. Sudirman Kav 21, Jakarta Selatan', 'Budi Santoso', '+6281199990001',
			'Riwayat perawatan pasca operasi ringan', 'O+', 'Penisilin', 'Tidak ada', $2, $2
		)
		ON CONFLICT (user_id) DO NOTHING
	`
	if _, err := tx.Exec(ctx, profileSQL, ids.patientID, now); err != nil {
		return fmt.Errorf("seed patient profile error: %w", err)
	}
	return nil
}

func seedProviders(ctx context.Context, tx pgx.Tx, ids seedIDs, now time.Time, publish SeedSnapshot) error {
	providers := []struct {
		id       uuid.UUID
		userID   uuid.UUID
		str      string
		sip      string
		spec     string
		rate     decimal.Decimal
		bio      string
		verified bool
		status   string
		rating   decimal.Decimal
		totalRev int
	}{
		{ids.doctorProviderID, ids.doctorUserID, "STR-DOC-001122", "SIP-DOC-001122", "Spesialis Penyakit Dalam", decimal.NewFromInt(150000), "Dokter spesialis penyakit dalam dengan fokus perawatan metabolik.", true, "VERIFIED", decimal.RequireFromString("4.90"), 42},
		{ids.nurseProviderID, ids.nurseUserID, "STR-NURSE-998877", "SIP-NURSE-998877", "Perawat Medis & Luka", decimal.NewFromInt(200000), "Perawat home care berpengalaman pada perawatan luka pasca operasi.", true, "VERIFIED", decimal.RequireFromString("4.85"), 28},
		{ids.unverifiedNurseProviderID, ids.unverifiedNurseUserID, "STR-NURSE-001100", "SIP-NURSE-001100", "Perawat Home Care Umum", decimal.NewFromInt(175000), "Menunggu verifikasi berkas STR/SIP oleh administrator.", false, "PENDING", decimal.Zero, 0},
		{ids.physioProviderID, ids.physioUserID, "STR-PHYSIO-445566", "SIP-PHYSIO-445566", "Fisioterapis Rehabilitasi", decimal.NewFromInt(220000), "Fisioterapis rehabilitasi gerak pasca stroke dan cedera ortopedi.", true, "VERIFIED", decimal.RequireFromString("4.80"), 19},
	}

	providerSQL := `
		INSERT INTO healthcare_providers (
			id, user_id, str_number, sip_number, specialization, hourly_rate,
			bio, rating, total_reviews, is_verified, verification_status, verified_at, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5, $6,
			$7, $8, $9, $10, $11, $12, $13, $13
		)
		ON CONFLICT (user_id) DO NOTHING
	`
	for _, p := range providers {
		var verifiedAt *time.Time
		if p.verified {
			ts := now
			verifiedAt = &ts
		}
		result, err := tx.Exec(
			ctx,
			providerSQL,
			p.id, p.userID, p.str, p.sip, p.spec, p.rate, p.bio, p.rating, p.totalRev, p.verified, p.status, verifiedAt, now,
		)
		if err != nil {
			return fmt.Errorf("seed provider %s error: %w", p.str, err)
		}
		if publish != nil && result.RowsAffected() > 0 {
			if err := publish(ctx, tx, p.id); err != nil {
				return err
			}
		}
	}
	return nil
}

func seedServicesAndLinks(ctx context.Context, tx pgx.Tx, ids seedIDs, now time.Time) error {
	services := []struct {
		id       uuid.UUID
		name     string
		category string
		desc     string
		rate     decimal.Decimal
	}{
		{ids.service1ID, "Perawatan Luka Medis Pasca Operasi", "Nursing", "Perawatan luka steril dan penggantian perban di rumah", decimal.NewFromInt(180000)},
		{ids.service2ID, "Kunjungan Dokter Umum ke Rumah", "General Medical", "Pemeriksaan medis umum dan evaluasi kesehatan berkala", decimal.NewFromInt(250000)},
		{ids.service3ID, "Fisioterapi & Pemulihan Stroke", "Physiotherapy", "Sesi fisioterapi terpandu rehabilitasi fisik", decimal.NewFromInt(220000)},
	}

	serviceSQL := `
		INSERT INTO service_catalogs (id, service_name, category, description, base_rate, is_active, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, true, $6, $6)
		ON CONFLICT (service_name) DO NOTHING
	`
	for _, s := range services {
		if _, err := tx.Exec(ctx, serviceSQL, s.id, s.name, s.category, s.desc, s.rate, now); err != nil {
			return fmt.Errorf("seed service %s error: %w", s.name, err)
		}
	}

	providerServicesSQL := `
		INSERT INTO provider_services (provider_id, service_id, custom_rate, created_at)
		VALUES ($1, $2, NULL, $3)
		ON CONFLICT (provider_id, service_id) DO NOTHING
	`
	links := []struct {
		providerID uuid.UUID
		serviceID  uuid.UUID
	}{
		{ids.nurseProviderID, ids.service1ID},
		{ids.doctorProviderID, ids.service2ID},
		{ids.physioProviderID, ids.service3ID},
	}
	for _, l := range links {
		if _, err := tx.Exec(ctx, providerServicesSQL, l.providerID, l.serviceID, now); err != nil {
			return fmt.Errorf("seed provider_services error: %w", err)
		}
	}
	return nil
}

func seedDoctorSchedules(ctx context.Context, tx pgx.Tx, ids seedIDs, now time.Time) error {
	scheduleSQL := `
		INSERT INTO doctor_schedules (doctor_id, day_of_week, start_time, end_time, max_quota, is_active, created_at, updated_at)
		VALUES ($1, $2, '09:00:00', '17:00:00', 10, true, $3, $3)
		ON CONFLICT (doctor_id, day_of_week, start_time) DO NOTHING
	`
	for day := 1; day <= 5; day++ {
		if _, err := tx.Exec(ctx, scheduleSQL, ids.doctorProviderID, day, now); err != nil {
			return fmt.Errorf("seed doctor_schedules day %d error: %w", day, err)
		}
	}
	return nil
}

func seedAmbulanceResources(ctx context.Context, tx pgx.Tx, ids seedIDs, now time.Time) error {
	fleets := []struct {
		id       uuid.UUID
		plate    string
		model    string
		driverID uuid.UUID
		lat      float64
		lng      float64
	}{
		{ids.fleet1ID, "B 1122 EM", "Toyota HiAce Emergency Transport", ids.driver1UserID, -6.195000, 106.839000},
		{ids.fleet2ID, "B 3344 EM", "Mercedes Sprinter Advanced ICU", ids.driver2UserID, -6.210000, 106.815000},
	}

	fleetSQL := `
		INSERT INTO ambulance_fleets (
			id, vehicle_plate_number, model_name, driver_id, operational_status,
			is_active, current_location, latitude, longitude, last_location_updated_at, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, 'AVAILABLE',
			true, ST_SetSRID(ST_MakePoint($6, $5), 4326), $5, $6, $7, $7, $7
		)
		ON CONFLICT (vehicle_plate_number) DO NOTHING
	`
	for _, f := range fleets {
		if _, err := tx.Exec(ctx, fleetSQL, f.id, f.plate, f.model, f.driverID, f.lat, f.lng, now); err != nil {
			return fmt.Errorf("seed ambulance_fleet %s error: %w", f.plate, err)
		}
	}

	areaSQL := `
		INSERT INTO ambulance_coverage_areas (
			area_code, area_name, boundary, base_fare, per_km_fare, is_active, created_at, updated_at
		) VALUES (
			'DKI-JKT-01',
			'Jakarta Pusat & Selatan',
			ST_GeomFromText('POLYGON((106.75 -6.30, 106.90 -6.30, 106.90 -6.15, 106.75 -6.15, 106.75 -6.30))', 4326),
			$1, $2, true, $3, $3
		)
		ON CONFLICT (area_code) DO NOTHING
	`
	if _, err := tx.Exec(ctx, areaSQL, decimal.NewFromInt(150000), decimal.NewFromInt(15000), now); err != nil {
		return fmt.Errorf("seed ambulance_coverage_areas error: %w", err)
	}
	return nil
}
