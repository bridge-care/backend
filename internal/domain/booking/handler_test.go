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
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/domain/booking"
	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/testutil"
)

func signBookingTestJWT(t *testing.T, secret string, userID string, providerID *string, role string, verified bool) string {
	t.Helper()
	claims := &middleware.UserClaims{
		UserID:     userID,
		ProviderID: providerID,
		Role:       role,
		IsVerified: verified,
		TokenType:  "access",
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        uuid.NewString(),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
	}
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(secret))
	if err != nil {
		t.Fatalf("sign jwt error: %v", err)
	}
	return tok
}

func setupBookingTestRouter(t *testing.T, env *testutil.TestEnv) (*chi.Mux, string) {
	t.Helper()
	if err := database.SeedAll(context.Background(), env.PGPool); err != nil {
		t.Fatalf("seed db error: %v", err)
	}
	secret := "booking-handler-test-secret"
	svc := booking.NewService(booking.NewRepository(env.PGPool), env.RedisClient, &stubPaymentInitiator{})
	h := booking.NewHandler(svc)
	r := chi.NewRouter()
	h.RegisterRoutes(r, middleware.Authenticate(secret))
	return r, secret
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
	r, secret := setupBookingTestRouter(t, env)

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

	patientToken := signBookingTestJWT(t, secret, patientID, nil, "PATIENT", false)
	payload := booking.CreateBookingRequest{
		HealthcareProviderID: uuid.MustParse(nurseProviderID), StartTime: start, EndTime: start.Add(time.Hour), ServiceAddress: "Jakarta",
	}
	createRec := doBookingHTTP(t, r, http.MethodPost, "/api/v1/bookings", payload, patientToken)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 on create booking, got %d body=%s", createRec.Code, createRec.Body.String())
	}
	bookingID := decodeBookingIDFromCreate(t, createRec)

	nurseToken := signBookingTestJWT(t, secret, nurseUserID, &nurseProviderID, "NURSE", true)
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
	r, secret := setupBookingTestRouter(t, env)

	nurseProviderID := "31000000-0000-0000-0000-000000000003"
	nurseUserID := "30000000-0000-0000-0000-000000000003"
	patientID := "60000000-0000-0000-0000-000000000006"
	patientToken := signBookingTestJWT(t, secret, patientID, nil, "PATIENT", false)
	nurseToken := signBookingTestJWT(t, secret, nurseUserID, &nurseProviderID, "NURSE", true)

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
