package booking_test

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
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/domain/booking"
	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/platform/token"
	"github.com/bridge-care/backend/internal/platform/token/tokentest"
	"github.com/bridge-care/backend/internal/testutil"
)

func setupBookingTestRouter(t *testing.T, env *testutil.TestEnv) (*chi.Mux, *token.Signer) {
	t.Helper()
	if err := database.SeedAll(context.Background(), env.PGPool); err != nil {
		t.Fatalf("seed db error: %v", err)
	}
	signer, verifier := tokentest.New(t)
	svc := booking.NewService(booking.NewRepository(env.PGPool), env.RedisClient, &stubPaymentInitiator{})
	h := booking.NewHandler(svc)
	r := chi.NewRouter()
	h.RegisterRoutes(r, middleware.Authenticate(verifier))
	return r, signer
}

func doBookingHTTP(t *testing.T, r http.Handler, method string, path string, body any, bearer string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode request error: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func decodeBookingIDFromCreate(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var env struct {
		Data booking.CreateBookingResponse `json:"data"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&env); err != nil {
		t.Fatalf("decode create response error: %v", err)
	}
	return env.Data.BookingID.String()
}

func TestBookingHandlerProvidersSlotsAndCancel(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	r, signer := setupBookingTestRouter(t, env)

	if rec := doBookingHTTP(t, r, http.MethodGet, "/api/v1/providers?role=NURSE", nil, ""); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on GET /providers, got %d", rec.Code)
	}

	nurseProviderID := "31000000-0000-0000-0000-000000000003"
	nurseUserID := "30000000-0000-0000-0000-000000000003"
	patientID := "60000000-0000-0000-0000-000000000006"
	start := jakartaTomorrowHour(11)

	if rec := doBookingHTTP(t, r, http.MethodGet, "/api/v1/providers/"+nurseProviderID+"/slots?date="+start.Format("2006-01-02"), nil, ""); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on GET /slots, got %d", rec.Code)
	}

	patientToken := tokentest.Access(t, signer, token.Claims{UserID: patientID, ProviderID: nil, Role: "PATIENT", IsVerified: false})
	payload := booking.CreateBookingRequest{
		HealthcareProviderID: uuid.MustParse(nurseProviderID), StartTime: start, EndTime: start.Add(time.Hour), ServiceAddress: "Jakarta",
	}
	createRec := doBookingHTTP(t, r, http.MethodPost, "/api/v1/bookings", payload, patientToken)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 on create booking, got %d body=%s", createRec.Code, createRec.Body.String())
	}
	bookingID := decodeBookingIDFromCreate(t, createRec)

	nurseToken := tokentest.Access(t, signer, token.Claims{UserID: nurseUserID, ProviderID: &nurseProviderID, Role: "NURSE", IsVerified: true})
	if rec := doBookingHTTP(t, r, http.MethodGet, "/api/v1/bookings", nil, nurseToken); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on nurse GET /bookings, got %d", rec.Code)
	}
	if rec := doBookingHTTP(t, r, http.MethodPatch, "/api/v1/bookings/"+bookingID+"/status", map[string]string{"status": "CANCELLED"}, patientToken); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on patient cancel, got %d", rec.Code)
	}
	if rec := doBookingHTTP(t, r, http.MethodPost, "/api/v1/bookings", payload, patientToken); rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 after cancel released buckets, got %d", rec.Code)
	}
}

func TestBookingHandlerStatusAndSummaryEndpoints(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	r, signer := setupBookingTestRouter(t, env)

	nurseProviderID := "31000000-0000-0000-0000-000000000003"
	nurseUserID := "30000000-0000-0000-0000-000000000003"
	patientID := "60000000-0000-0000-0000-000000000006"
	patientToken := tokentest.Access(t, signer, token.Claims{UserID: patientID, ProviderID: nil, Role: "PATIENT", IsVerified: false})
	nurseToken := tokentest.Access(t, signer, token.Claims{UserID: nurseUserID, ProviderID: &nurseProviderID, Role: "NURSE", IsVerified: true})

	start := jakartaTomorrowHour(15)
	createRec := doBookingHTTP(t, r, http.MethodPost, "/api/v1/bookings", booking.CreateBookingRequest{
		HealthcareProviderID: uuid.MustParse(nurseProviderID),
		StartTime:            start,
		EndTime:              start.Add(time.Hour),
		ServiceAddress:       "Jakarta Selatan",
	}, patientToken)
	var createEnv struct {
		Data booking.CreateBookingResponse `json:"data"`
	}
	_ = json.NewDecoder(createRec.Body).Decode(&createEnv)
	bookingID := createEnv.Data.BookingID.String()

	if _, err := env.PGPool.Exec(context.Background(), "UPDATE home_care_bookings SET status = 'IN_SERVICE' WHERE id = $1", bookingID); err != nil {
		t.Fatalf("set IN_SERVICE error: %v", err)
	}

	sumRec := doBookingHTTP(t, r, http.MethodPost, "/api/v1/bookings/"+bookingID+"/summary", booking.CreateSummaryRequest{
		BloodPressure: "118/78 mmHg", HeartRateBPM: 72, TemperatureCelsius: decimal.RequireFromString("36.5"), ClinicalNotes: "Kondisi stabil",
	}, nurseToken)
	if sumRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 on summary creation, got %d body=%s", sumRec.Code, sumRec.Body.String())
	}

	getRec := doBookingHTTP(t, r, http.MethodGet, "/api/v1/bookings/"+bookingID, nil, nurseToken)
	if getRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on nurse GET /bookings/{id}, got %d body=%s", getRec.Code, getRec.Body.String())
	}
}

func TestBookingHandlerServicesAndErrorBranches(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	r, signer := setupBookingTestRouter(t, env)
	patientID := "60000000-0000-0000-0000-000000000006"
	patientToken := tokentest.Access(t, signer, token.Claims{UserID: patientID, ProviderID: nil, Role: "PATIENT", IsVerified: false})
	driverToken := tokentest.Access(t, signer, token.Claims{UserID: "40000000-0000-0000-0000-000000000004", ProviderID: nil, Role: "AMBULANCE_DRIVER", IsVerified: false})

	if rec := doBookingHTTP(t, r, http.MethodGet, "/api/v1/services", nil, ""); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on GET /services, got %d", rec.Code)
	}
	if rec := doBookingHTTP(t, r, http.MethodGet, "/api/v1/providers/bad-uuid/slots", nil, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid provider UUID, got %d", rec.Code)
	}
	if rec := doBookingHTTP(t, r, http.MethodGet, "/api/v1/providers/31000000-0000-0000-0000-000000000003/slots?date=bad-date", nil, ""); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on invalid slot date, got %d", rec.Code)
	}
	if rec := doBookingHTTP(t, r, http.MethodPost, "/api/v1/bookings", booking.CreateBookingRequest{
		HealthcareProviderID: uuid.MustParse("31000000-0000-0000-0000-000000000033"),
		StartTime:            jakartaTomorrowHour(9),
		EndTime:              jakartaTomorrowHour(10),
		ServiceAddress:       "Jakarta",
	}, patientToken); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unverified provider booking, got %d", rec.Code)
	}
	if rec := doBookingHTTP(t, r, http.MethodGet, "/api/v1/bookings", nil, driverToken); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for driver GET /bookings, got %d", rec.Code)
	}
	if rec := doBookingHTTP(t, r, http.MethodGet, "/api/v1/bookings/"+uuid.NewString(), nil, patientToken); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown booking, got %d", rec.Code)
	}
}

func TestBookingHandlerMalformedAndTransitionErrors(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	r, signer := setupBookingTestRouter(t, env)
	patientID := "60000000-0000-0000-0000-000000000006"
	nurseProvID := "31000000-0000-0000-0000-000000000003"
	nurseUserID := "30000000-0000-0000-0000-000000000003"
	patientToken := tokentest.Access(t, signer, token.Claims{UserID: patientID, ProviderID: nil, Role: "PATIENT", IsVerified: false})
	nurseToken := tokentest.Access(t, signer, token.Claims{UserID: nurseUserID, ProviderID: &nurseProvID, Role: "NURSE", IsVerified: true})

	if rec := doBookingHTTP(t, r, http.MethodPost, "/api/v1/bookings", booking.CreateBookingRequest{
		HealthcareProviderID: uuid.New(), StartTime: jakartaTomorrowHour(9), EndTime: jakartaTomorrowHour(10), ServiceAddress: "Jakarta",
	}, patientToken); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 unknown provider, got %d", rec.Code)
	}
	if rec := doBookingHTTP(t, r, http.MethodPost, "/api/v1/bookings", booking.CreateBookingRequest{
		HealthcareProviderID: uuid.MustParse(nurseProvID), StartTime: jakartaTomorrowHour(9), EndTime: jakartaTomorrowHour(9).Add(30 * time.Minute), ServiceAddress: "Jakarta",
	}, patientToken); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 invalid duration, got %d", rec.Code)
	}
	if rec := doBookingHTTP(t, r, http.MethodGet, "/api/v1/bookings?page=1&limit=500", nil, nurseToken); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 paginated nurse bookings, got %d", rec.Code)
	}

	cRec := doBookingHTTP(t, r, http.MethodPost, "/api/v1/bookings", booking.CreateBookingRequest{
		HealthcareProviderID: uuid.MustParse(nurseProvID), StartTime: jakartaTomorrowHour(9), EndTime: jakartaTomorrowHour(10), ServiceAddress: "Jakarta",
	}, patientToken)
	bID := decodeBookingIDFromCreate(t, cRec)
	if rec := doBookingHTTP(t, r, http.MethodPatch, "/api/v1/bookings/"+bID+"/status", map[string]string{"status": "COMPLETED"}, nurseToken); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 invalid transition PENDING->COMPLETED, got %d", rec.Code)
	}
	if rec := doBookingHTTP(t, r, http.MethodPost, "/api/v1/bookings/"+bID+"/summary", booking.CreateSummaryRequest{
		BloodPressure: "120/80", HeartRateBPM: 70, TemperatureCelsius: decimal.RequireFromString("36.5"), ClinicalNotes: "Note",
	}, nurseToken); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 summary on PENDING_PAYMENT booking, got %d", rec.Code)
	}
}

func TestBookingHandlerBadIDsVitalsAdminAndSnapFailure(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	r, signer := setupBookingTestRouter(t, env)
	adminToken := tokentest.Access(t, signer, token.Claims{UserID: "10000000-0000-0000-0000-000000000001", ProviderID: nil, Role: "ADMIN", IsVerified: false})
	nurseProvID := "31000000-0000-0000-0000-000000000003"
	nurseToken := tokentest.Access(t, signer, token.Claims{UserID: "30000000-0000-0000-0000-000000000003", ProviderID: &nurseProvID, Role: "NURSE", IsVerified: true})
	unverifiedProvID := "31000000-0000-0000-0000-000000000033"
	unverifiedToken := tokentest.Access(t, signer, token.Claims{UserID: "30000000-0000-0000-0000-000000000033", ProviderID: &unverifiedProvID, Role: "NURSE", IsVerified: false})

	if rec := doBookingHTTP(t, r, http.MethodGet, "/api/v1/bookings/bad-uuid", nil, adminToken); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad booking UUID, got %d", rec.Code)
	}
	if rec := doBookingHTTP(t, r, http.MethodGet, "/api/v1/bookings", nil, adminToken); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 admin bookings list, got %d", rec.Code)
	}
	if rec := doBookingHTTP(t, r, http.MethodPatch, "/api/v1/bookings/bad-uuid/status", map[string]string{"status": "IN_TRANSIT"}, nurseToken); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad UUID on status update, got %d", rec.Code)
	}

	bID := uuid.New()
	_, err := env.PGPool.Exec(t.Context(), `
		INSERT INTO home_care_bookings (id, booking_code, patient_id, healthcare_provider_id, booking_period, service_address, service_latitude, service_longitude, base_price, total_price, status)
		VALUES ($1, 'HC-VAL-1', '60000000-0000-0000-0000-000000000006', $2, tstzrange($3, $4, '[)'), 'Jakarta', -6.2, 106.8, 200000, 200000, 'IN_SERVICE')
	`, bID, nurseProvID, jakartaTomorrowHour(16), jakartaTomorrowHour(17))
	if err != nil {
		t.Fatalf("insert IN_SERVICE booking error: %v", err)
	}
	if rec := doBookingHTTP(t, r, http.MethodPost, "/api/v1/bookings/"+bID.String()+"/summary", booking.CreateSummaryRequest{
		BloodPressure: "120/80", HeartRateBPM: 500, TemperatureCelsius: decimal.RequireFromString("36.5"), ClinicalNotes: "Bad HR",
	}, nurseToken); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 out-of-range heart_rate_bpm, got %d", rec.Code)
	}
	if rec := doBookingHTTP(t, r, http.MethodPost, "/api/v1/bookings/"+bID.String()+"/summary", booking.CreateSummaryRequest{
		BloodPressure: "120/80", HeartRateBPM: 75, TemperatureCelsius: decimal.RequireFromString("36.5"), ClinicalNotes: "Unverified",
	}, unverifiedToken); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 unverified provider summary, got %d", rec.Code)
	}
}

func TestBookingHandlerDirectMissingClaimsBadJSONAndDBOverlap(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	if err := database.SeedAll(context.Background(), env.PGPool); err != nil {
		t.Fatalf("seed db error: %v", err)
	}
	noRedisSvc := booking.NewService(booking.NewRepository(env.PGPool), nil, &stubPaymentInitiator{})
	h := booking.NewHandler(noRedisSvc)
	patientID := uuid.MustParse("60000000-0000-0000-0000-000000000006")
	nurseProvID := uuid.MustParse("31000000-0000-0000-0000-000000000003")

	start := jakartaTomorrowHour(13)
	reqBody := &booking.CreateBookingRequest{HealthcareProviderID: nurseProvID, StartTime: start, EndTime: start.Add(time.Hour), ServiceAddress: "Jakarta"}
	if _, err := noRedisSvc.CreateBooking(context.Background(), patientID, reqBody); err != nil {
		t.Fatalf("first booking without redis failed: %v", err)
	}
	if _, err := noRedisSvc.CreateBooking(context.Background(), patientID, reqBody); err == nil {
		t.Fatalf("expected DB overlap error on second booking without redis")
	}

	for _, fn := range []http.HandlerFunc{h.CreateBooking, h.ListBookings, h.GetBooking, h.UpdateBookingStatus, h.CreateActionSummary} {
		rec := httptest.NewRecorder()
		fn(rec, httptest.NewRequest(http.MethodGet, "/x", nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 without claims, got %d", rec.Code)
		}
	}

	r, signer := setupBookingTestRouter(t, env)
	patientToken := tokentest.Access(t, signer, token.Claims{UserID: patientID.String(), ProviderID: nil, Role: "PATIENT", IsVerified: false})
	badJSON := httptest.NewRequest(http.MethodPost, "/api/v1/bookings", bytes.NewBufferString("{bad"))
	badJSON.Header.Set("Authorization", "Bearer "+patientToken)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, badJSON)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 malformed booking json, got %d", rec.Code)
	}
}

func TestBookingHandlerDuplicateSummaryForbiddenRoleAndBadBodies(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	r, signer := setupBookingTestRouter(t, env)
	patientID := "60000000-0000-0000-0000-000000000006"
	nurseProvID := "31000000-0000-0000-0000-000000000003"
	nurseUserID := "30000000-0000-0000-0000-000000000003"
	patientToken := tokentest.Access(t, signer, token.Claims{UserID: patientID, ProviderID: nil, Role: "PATIENT", IsVerified: false})
	nurseToken := tokentest.Access(t, signer, token.Claims{UserID: nurseUserID, ProviderID: &nurseProvID, Role: "NURSE", IsVerified: true})

	bID := uuid.New()
	_, _ = env.PGPool.Exec(context.Background(), `
		INSERT INTO home_care_bookings (id, booking_code, patient_id, healthcare_provider_id, booking_period, service_address, service_latitude, service_longitude, base_price, total_price, status)
		VALUES ($1, 'HC-SUM-DUP', $2, $3, tstzrange($4, $5, '[)'), 'Jakarta', -6.2, 106.8, 200000, 200000, 'IN_SERVICE')
	`, bID, patientID, nurseProvID, jakartaTomorrowHour(15), jakartaTomorrowHour(16))

	sum := booking.CreateSummaryRequest{BloodPressure: "120/80", HeartRateBPM: 72, TemperatureCelsius: decimal.RequireFromString("36.5"), ClinicalNotes: "OK"}
	if rec := doBookingHTTP(t, r, http.MethodPost, "/api/v1/bookings/"+bID.String()+"/summary", sum, patientToken); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 patient trying to create summary, got %d", rec.Code)
	}
	if rec := doBookingHTTP(t, r, http.MethodPost, "/api/v1/bookings/"+bID.String()+"/summary", sum, nurseToken); rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 summary creation, got %d", rec.Code)
	}
	if rec := doBookingHTTP(t, r, http.MethodPost, "/api/v1/bookings/"+bID.String()+"/summary", sum, nurseToken); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 duplicate summary, got %d", rec.Code)
	}

	badPatch := httptest.NewRequest(http.MethodPatch, "/api/v1/bookings/"+bID.String()+"/status", bytes.NewBufferString("{bad"))
	badPatch.Header.Set("Authorization", "Bearer "+nurseToken)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, badPatch)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 malformed status body, got %d", rec.Code)
	}
}

func TestBookingHandlerBadSummaryInputsAndAdminSummary(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	r, signer := setupBookingTestRouter(t, env)
	adminToken := tokentest.Access(t, signer, token.Claims{UserID: "10000000-0000-0000-0000-000000000001", ProviderID: nil, Role: "ADMIN", IsVerified: false})
	nurseProvID := "31000000-0000-0000-0000-000000000003"
	docUserNoProv := tokentest.Access(t, signer, token.Claims{UserID: "20000000-0000-0000-0000-000000000002", ProviderID: nil, Role: "DOCTOR", IsVerified: true})

	if rec := doBookingHTTP(t, r, http.MethodGet, "/api/v1/bookings", nil, docUserNoProv); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 empty list for doctor claim missing provider_id, got %d", rec.Code)
	}
	if rec := doBookingHTTP(t, r, http.MethodPost, "/api/v1/bookings/bad-uuid/summary", nil, adminToken); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 invalid booking UUID on summary, got %d", rec.Code)
	}
	badJSON := httptest.NewRequest(http.MethodPost, "/api/v1/bookings/"+uuid.NewString()+"/summary", bytes.NewBufferString("{bad"))
	badJSON.Header.Set("Authorization", "Bearer "+adminToken)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, badJSON)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad summary json, got %d", rec.Code)
	}

	bID := uuid.New()
	_, _ = env.PGPool.Exec(context.Background(), `
		INSERT INTO home_care_bookings (id, booking_code, patient_id, healthcare_provider_id, booking_period, service_address, service_latitude, service_longitude, base_price, total_price, status)
		VALUES ($1, 'HC-ADM-SUM', '60000000-0000-0000-0000-000000000006', $2, tstzrange($3, $4, '[)'), 'Jakarta', -6.2, 106.8, 200000, 200000, 'COMPLETED')
	`, bID, nurseProvID, jakartaTomorrowHour(8), jakartaTomorrowHour(9))
	if rec := doBookingHTTP(t, r, http.MethodPost, "/api/v1/bookings/"+bID.String()+"/summary", booking.CreateSummaryRequest{
		BloodPressure: "", HeartRateBPM: 72, TemperatureCelsius: decimal.RequireFromString("36.5"), ClinicalNotes: "",
	}, adminToken); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 empty blood_pressure, got %d", rec.Code)
	}
	if rec := doBookingHTTP(t, r, http.MethodPost, "/api/v1/bookings/"+bID.String()+"/summary", booking.CreateSummaryRequest{
		BloodPressure: "120/80", HeartRateBPM: 72, TemperatureCelsius: decimal.RequireFromString("25.0"), ClinicalNotes: "Cold",
	}, adminToken); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 out-of-range temperature, got %d", rec.Code)
	}
	if rec := doBookingHTTP(t, r, http.MethodPost, "/api/v1/bookings/"+bID.String()+"/summary", booking.CreateSummaryRequest{
		BloodPressure: "120/80", HeartRateBPM: 72, TemperatureCelsius: decimal.RequireFromString("36.5"), ClinicalNotes: "Verified by admin",
	}, adminToken); rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 admin summary on COMPLETED booking, got %d", rec.Code)
	}
}
