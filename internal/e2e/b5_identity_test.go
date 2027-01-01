package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/domain/ambulance"
	"github.com/bridge-care/backend/internal/domain/booking"
	"github.com/bridge-care/backend/internal/domain/consultation"
	"github.com/bridge-care/backend/internal/domain/payment"
	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/platform/response"
	"github.com/bridge-care/backend/internal/testutil"
)

func TestB5WritesRejectUnknownIdentity(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	if err := database.SeedAll(t.Context(), env.PGPool); err != nil {
		t.Fatal(err)
	}
	missing := uuid.New()
	patient := "60000000-0000-0000-0000-000000000006"
	doctor := uuid.MustParse("21000000-0000-0000-0000-000000000002")
	doctorUser := "20000000-0000-0000-0000-000000000002"
	nurse := uuid.MustParse("31000000-0000-0000-0000-000000000003")
	admin := "10000000-0000-0000-0000-000000000001"
	jakarta := time.FixedZone("Asia/Jakarta", 7*3600)
	tomorrow := time.Now().In(jakarta).AddDate(0, 0, 1)
	start := time.Date(tomorrow.Year(), tomorrow.Month(), tomorrow.Day(), 10, 0, 0, 0, jakarta)
	if _, err := env.PGPool.Exec(t.Context(), `INSERT INTO doctor_schedules (doctor_id,day_of_week,start_time,end_time,max_quota,is_active)
 VALUES ($1,$2,'00:00','23:59',5,true) ON CONFLICT (doctor_id,day_of_week,start_time) DO NOTHING`, doctor, int(start.Weekday())); err != nil {
		t.Fatal(err)
	}
	bookingID := uuid.New()
	if _, err := env.PGPool.Exec(t.Context(), `INSERT INTO home_care_bookings(id,booking_code,patient_id,healthcare_provider_id,booking_period,service_address,service_latitude,service_longitude,base_price,total_price,status)
 VALUES ($1,'B5-MISSING-PROVIDER',$2,$3,tstzrange($4,$5,'[)'),'Jakarta',-6.2,106.8,200000,200000,'IN_SERVICE')`, bookingID, patient, missing, start, start.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	cfg := &config.Config{AppEnv: "development"}
	pay := payment.NewService(payment.NewRepository(env.PGPool), cfg, env.RedisClient)
	for _, tc := range []struct {
		name, method, path, role, user string
		provider                       *uuid.UUID
		body                           any
		status                         int
		code                           string
	}{
		{"booking provider", "POST", "/api/v1/bookings", "PATIENT", patient, nil, booking.CreateBookingRequest{HealthcareProviderID: missing, StartTime: start, EndTime: start.Add(time.Hour), ServiceAddress: "Jakarta"}, 404, "NOT_FOUND"},
		{"booking patient", "POST", "/api/v1/bookings", "PATIENT", missing.String(), nil, booking.CreateBookingRequest{HealthcareProviderID: nurse, StartTime: start, EndTime: start.Add(time.Hour), ServiceAddress: "Jakarta"}, 503, "SERVICE_UNAVAILABLE"},
		{"summary provider", "POST", "/api/v1/bookings/" + bookingID.String() + "/summary", "NURSE", "30000000-0000-0000-0000-000000000003", &missing, booking.CreateSummaryRequest{BloodPressure: "120/80", HeartRateBPM: 80, TemperatureCelsius: decimal.NewFromInt(37), ClinicalNotes: "Catatan"}, 404, "BOOKING_NOT_FOUND"},
		{"consultation doctor", "POST", "/api/v1/consultations", "PATIENT", patient, nil, consultation.CreateConsultationRequest{DoctorID: missing, ScheduledStart: &start}, 404, "NOT_FOUND"},
		{"consultation patient", "POST", "/api/v1/consultations", "PATIENT", missing.String(), nil, consultation.CreateConsultationRequest{DoctorID: doctor, ScheduledStart: &start}, 503, "SERVICE_UNAVAILABLE"},
		{"schedule doctor", "PUT", "/api/v1/doctors/me/schedules", "DOCTOR", doctorUser, &missing, consultation.UpsertDoctorSchedulesRequest{Schedules: []consultation.UpsertScheduleItem{{DayOfWeek: 1, StartTime: "09:00", EndTime: "12:00", MaxQuota: 2, IsActive: true}}}, 503, "SERVICE_UNAVAILABLE"},
		{"ambulance patient", "POST", "/api/v1/ambulance/requests", "PATIENT", missing.String(), nil, ambulance.CreateAmbulanceRequest{PickupAddress: "Jakarta", PickupLatitude: -6.1912, PickupLongitude: 106.8415}, 503, "SERVICE_UNAVAILABLE"},
		{"fleet driver", "POST", "/api/v1/admin/fleets", "ADMIN", admin, nil, ambulance.CreateFleetRequest{DriverID: missing.String(), VehiclePlateNumber: "B 9991 ZZ", ModelName: "Van"}, 422, "VALIDATION_ERROR"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router := chi.NewRouter()
			claims := &middleware.UserClaims{UserID: tc.user, Role: tc.role, IsVerified: true}
			if tc.provider != nil {
				value := tc.provider.String()
				claims.ProviderID = &value
			}
			auth := func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), middleware.UserContextKey, claims)))
				})
			}
			booking.NewHandler(booking.NewService(booking.NewRepository(env.PGPool), env.RedisClient, pay)).RegisterRoutes(router, auth)
			consultation.NewHandler(consultation.NewService(consultation.NewRepository(env.PGPool), env.RedisClient, pay, nil, cfg), nil).RegisterRoutes(router, auth)
			fleet := ambulance.NewHandler(ambulance.NewService(ambulance.NewRepository(env.PGPool), env.RedisClient, pay, nil, cfg), nil)
			fleet.RegisterRoutes(router, auth)
			fleet.RegisterAdminRoutes(router, auth)
			body, err := json.Marshal(tc.body)
			if err != nil {
				t.Fatal(err)
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, bytes.NewReader(body)))
			var got response.ErrorEnvelope
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != tc.status || got.Error.Code != tc.code {
				t.Fatalf("got %d %s; want %d %s: %v", rec.Code, rec.Body.String(), tc.status, tc.code, err)
			}
		})
	}
}

func TestB5IdentityWaitDoesNotOccupySmallPool(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	if err := database.SeedAll(t.Context(), env.PGPool); err != nil {
		t.Fatal(err)
	}
	cfg := env.PGPool.Config().Copy()
	cfg.MaxConns, cfg.MinConns = 2, 0
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	doctor := uuid.New()
	repo := consultation.NewRepository(pool)
	ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
	defer cancel()
	done := make(chan error, 6)
	for range cap(done) {
		go func() {
			_, err := repo.ReplaceDoctorSchedulesTx(ctx, doctor, nil, audit.Actor{Role: "SYSTEM"})
			done <- err
		}()
	}
	testutil.WaitIdentity(t, func(context.Context) (bool, error) { return pool.Stat().AcquireCount() >= 2, nil })
	writeCtx, stop := context.WithTimeout(ctx, 500*time.Millisecond)
	_, writeErr := pool.Exec(writeCtx, `INSERT INTO consultation_providers (id,user_id,is_verified,hourly_rate) VALUES ($1,$2,true,150000)`, doctor, uuid.MustParse("20000000-0000-0000-0000-000000000002"))
	stop()
	for range cap(done) {
		if err := <-done; err != nil {
			t.Errorf("schedule request: %v", err)
		}
	}
	if writeErr != nil {
		t.Fatalf("late projection could not acquire pool connection: %v", writeErr)
	}
}
