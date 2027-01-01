package e2e_test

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

	"github.com/bridge-care/backend/internal/domain/ambulance"
	"github.com/bridge-care/backend/internal/domain/auth"
	"github.com/bridge-care/backend/internal/domain/booking"
	"github.com/bridge-care/backend/internal/domain/payment"
	"github.com/bridge-care/backend/internal/domain/reporting"
	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/platform/response"
	"github.com/bridge-care/backend/internal/platform/token"
	"github.com/bridge-care/backend/internal/platform/token/tokentest"
	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/internal/testutil/sagatest"
)

func doAdminHTTP(t *testing.T, r http.Handler, method, path string, body any, bearer string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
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

func setupAdminRouter(t *testing.T, env *testutil.TestEnv) (*chi.Mux, string, string, *audit.AuditService) {
	t.Helper()
	if err := database.SeedAll(context.Background(), env.PGPool); err != nil {
		t.Fatalf("seed admin test db error: %v", err)
	}
	signer, verifier := tokentest.New(t)
	auditSvc := audit.NewAuditService(env.PGPool, "reporting")
	cfg := &config.Config{RefreshTokenExpiryDays: 7}
	authSvc := auth.NewService(auth.NewRepository(env.PGPool), cfg, env.RedisClient, signer)
	pay := payment.NewService(payment.NewRepository(env.PGPool), cfg, env.RedisClient)
	book := booking.NewService(booking.NewRepository(env.PGPool), env.RedisClient, pay)
	amb := ambulance.NewService(ambulance.NewRepository(env.PGPool), env.RedisClient, pay, nil, cfg)
	authSvc.SetAuditLogger(audit.NewAuditService(env.PGPool, "identity"))
	r := chi.NewRouter()
	mw := middleware.Authenticate(verifier)
	auth.NewHandler(authSvc, false, 7).RegisterAdminRoutes(r, mw)
	payment.NewHandler(pay).RegisterAdminRoutes(r, mw)
	ambulance.NewHandler(amb, nil).RegisterAdminRoutes(r, mw)
	booking.NewHandler(book).RegisterAdminRoutes(r, mw)
	reporting.NewHandler(reporting.NewService(reporting.NewRepository(env.PGPool))).RegisterAdminRoutes(r, mw)

	adminTok := tokentest.Access(t, signer, token.Claims{UserID: "10000000-0000-0000-0000-000000000001", Email: "admin@bridgecare.id", Role: "ADMIN", IsVerified: true})
	patientTok := tokentest.Access(t, signer, token.Claims{UserID: "60000000-0000-0000-0000-000000000006", Email: "sarah.santoso@bridgecare.id", Role: "PATIENT", IsVerified: true})
	return r, adminTok, patientTok, auditSvc
}

func TestCursorRoundTripAndValidation(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Microsecond)
	id := uuid.New()
	encoded := response.EncodeCursor(now, id)
	parsedT, parsedID, err := response.DecodeCursor(encoded)
	if err != nil || parsedT == nil || parsedID == nil || !parsedT.Equal(now) || *parsedID != id {
		t.Fatalf("expected clean cursor roundtrip, got t=%v id=%v err=%v", parsedT, parsedID, err)
	}
	if _, _, err := response.DecodeCursor(""); err != nil {
		t.Fatalf("expected empty cursor to succeed, got %v", err)
	}
	for _, bad := range []string{"not-base64!", "bm9fcGlwZQ", "YmFkLXRpbWV8MDAwMDAwMDAtMDAwMC0wMDAwLTAwMDAtMDAwMDAwMDAwMDAx", "MjAyNi0xMC0xMFQwMDowMDowMFp8YmFkLXV1aWQ"} {
		if _, _, err := response.DecodeCursor(bad); err == nil {
			t.Fatalf("expected ErrInvalidCursor for %q", bad)
		}
	}
}

func TestAdminProvidersServicesAndFleetsCRUD(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	r, adminTok, patientTok, _ := setupAdminRouter(t, env)
	sagatest.StartRelay(t, env)
	ctx := context.Background()

	recDeny := doAdminHTTP(t, r, http.MethodGet, "/api/v1/admin/providers", nil, patientTok)
	if recDeny.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin, got %d", recDeny.Code)
	}

	recList := doAdminHTTP(t, r, http.MethodGet, "/api/v1/admin/providers?verification_status=PENDING", nil, adminTok)
	if recList.Code != http.StatusOK {
		t.Fatalf("expected 200 list providers, got %d body=%s", recList.Code, recList.Body.String())
	}

	unverifiedID := "31000000-0000-0000-0000-000000000033"
	reasonBlank := "  "
	recBadReject := doAdminHTTP(t, r, http.MethodPatch, "/api/v1/admin/providers/"+unverifiedID+"/verify", auth.VerifyProviderRequest{Status: "REJECTED", RejectionReason: &reasonBlank}, adminTok)
	if recBadReject.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 rejecting without reason, got %d", recBadReject.Code)
	}
	reasonText := "Berkas STR buram"
	recReject := doAdminHTTP(t, r, http.MethodPatch, "/api/v1/admin/providers/"+unverifiedID+"/verify", auth.VerifyProviderRequest{Status: "REJECTED", RejectionReason: &reasonText}, adminTok)
	if recReject.Code != http.StatusOK {
		t.Fatalf("expected 200 reject provider, got %d body=%s", recReject.Code, recReject.Body.String())
	}
	recVerify := doAdminHTTP(t, r, http.MethodPatch, "/api/v1/admin/providers/"+unverifiedID+"/verify", auth.VerifyProviderRequest{Status: "VERIFIED"}, adminTok)
	if recVerify.Code != http.StatusOK {
		t.Fatalf("expected 200 verify provider, got %d body=%s", recVerify.Code, recVerify.Body.String())
	}

	providerID := uuid.MustParse(unverifiedID)
	bookingRepo := booking.NewRepository(env.PGPool)
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		providers, _, err := bookingRepo.ListProviders(ctx, "NURSE", "", 1, 100)
		for _, provider := range providers {
			if provider.ProviderID == providerID {
				return true, nil
			}
		}
		return false, err
	})

	recSvcList := doAdminHTTP(t, r, http.MethodGet, "/api/v1/admin/services", nil, adminTok)
	if recSvcList.Code != http.StatusOK {
		t.Fatalf("expected 200 list services, got %d", recSvcList.Code)
	}
	recSvcCreate := doAdminHTTP(t, r, http.MethodPost, "/api/v1/admin/services", booking.UpsertServiceRequest{
		ServiceName: "Terapi Infus Rumah",
		Category:    "HOME_CARE",
		Description: "Pemasangan infus di rumah",
		BaseRate:    decimal.NewFromInt(275000),
	}, adminTok)
	if recSvcCreate.Code != http.StatusCreated {
		t.Fatalf("expected 201 create service, got %d body=%s", recSvcCreate.Code, recSvcCreate.Body.String())
	}
	var svcEnv struct {
		Data booking.ServiceCatalog `json:"data"`
	}
	_ = json.NewDecoder(recSvcCreate.Body).Decode(&svcEnv)

	fraction := booking.UpsertServiceRequest{ServiceName: "Tarif Pecahan", Category: "HOME_CARE", BaseRate: decimal.RequireFromString("275000.25")}
	if rec := doAdminHTTP(t, r, http.MethodPost, "/api/v1/admin/services", fraction, adminTok); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("fractional catalog creation: %d %s", rec.Code, rec.Body)
	}
	fraction.ServiceName = "Terapi Infus Rumah"
	if rec := doAdminHTTP(t, r, http.MethodPut, "/api/v1/admin/services/"+svcEnv.Data.ID.String(), fraction, adminTok); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("fractional catalog edit: %d %s", rec.Code, rec.Body)
	}

	recSvcDup := doAdminHTTP(t, r, http.MethodPost, "/api/v1/admin/services", booking.UpsertServiceRequest{
		ServiceName: "Terapi Infus Rumah",
		Category:    "HOME_CARE",
		BaseRate:    decimal.NewFromInt(275000),
	}, adminTok)
	if recSvcDup.Code != http.StatusConflict {
		t.Fatalf("expected 409 duplicate service name, got %d", recSvcDup.Code)
	}

	recSvcUpd := doAdminHTTP(t, r, http.MethodPut, "/api/v1/admin/services/"+svcEnv.Data.ID.String(), booking.UpsertServiceRequest{
		ServiceName: "Terapi Infus Rumah Lanjut",
		Category:    "HOME_CARE",
		BaseRate:    decimal.NewFromInt(300000),
	}, adminTok)
	if recSvcUpd.Code != http.StatusOK {
		t.Fatalf("expected 200 update service, got %d body=%s", recSvcUpd.Code, recSvcUpd.Body.String())
	}
	recSvcDel := doAdminHTTP(t, r, http.MethodDelete, "/api/v1/admin/services/"+svcEnv.Data.ID.String(), nil, adminTok)
	if recSvcDel.Code != http.StatusOK {
		t.Fatalf("expected 200 soft deactivate service, got %d", recSvcDel.Code)
	}

	newDriverID := uuid.New()
	_, err := env.PGPool.Exec(ctx, `
		INSERT INTO users (id, email, password_hash, full_name, phone_number, role, is_active)
		VALUES ($1, $2, 'xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx', 'Driver Test Baru', $3, 'AMBULANCE_DRIVER', TRUE)
	`, newDriverID, "driver.baru@bridgecare.id", "+6281234567890")
	if err != nil {
		t.Fatalf("insert test driver user error: %v", err)
	}

	testutil.CopyIdentityFixtures(t, env)

	lat, lon := -6.22, 106.82
	recFleetCreate := doAdminHTTP(t, r, http.MethodPost, "/api/v1/admin/fleets", ambulance.CreateFleetRequest{
		VehiclePlateNumber: "B 9999 BRC",
		ModelName:          "Hyundai Staria Medic",
		DriverID:           newDriverID.String(),
		OperationalStatus:  "AVAILABLE",
		Latitude:           &lat,
		Longitude:          &lon,
	}, adminTok)
	if recFleetCreate.Code != http.StatusCreated {
		t.Fatalf("expected 201 create fleet, got %d body=%s", recFleetCreate.Code, recFleetCreate.Body.String())
	}
	var fleetEnv struct {
		Data ambulance.FleetItem `json:"data"`
	}
	_ = json.NewDecoder(recFleetCreate.Body).Decode(&fleetEnv)

	recBadDriver := doAdminHTTP(t, r, http.MethodPost, "/api/v1/admin/fleets", ambulance.CreateFleetRequest{
		VehiclePlateNumber: "B 8888 BRC",
		ModelName:          "HiAce Medic",
		DriverID:           "60000000-0000-0000-0000-000000000006",
	}, adminTok)
	if recBadDriver.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 invalid driver role, got %d body=%s", recBadDriver.Code, recBadDriver.Body.String())
	}

	_, _ = env.PGPool.Exec(ctx, `UPDATE ambulance_fleets SET operational_status = 'DISPATCHED' WHERE id = $1`, fleetEnv.Data.ID)
	recBusyDel := doAdminHTTP(t, r, http.MethodDelete, "/api/v1/admin/fleets/"+fleetEnv.Data.ID.String(), nil, adminTok)
	if recBusyDel.Code != http.StatusConflict {
		t.Fatalf("expected 409 refusing deactivate on DISPATCHED fleet, got %d", recBusyDel.Code)
	}
	maint := "MAINTENANCE"
	if recBusyUpd := doAdminHTTP(t, r, http.MethodPut, "/api/v1/admin/fleets/"+fleetEnv.Data.ID.String(), ambulance.UpdateFleetRequest{OperationalStatus: &maint}, adminTok); recBusyUpd.Code != http.StatusConflict {
		t.Fatalf("expected 409 refusing status change on DISPATCHED fleet, got %d", recBusyUpd.Code)
	}
	missingDriver := uuid.NewString()
	for _, tc := range []struct {
		id     uuid.UUID
		status int
		code   string
	}{
		{uuid.New(), http.StatusNotFound, "NOT_FOUND"},
		{fleetEnv.Data.ID, http.StatusConflict, "CONFLICT"},
	} {
		started := time.Now()
		rec := doAdminHTTP(t, r, http.MethodPut, "/api/v1/admin/fleets/"+tc.id.String(), ambulance.UpdateFleetRequest{DriverID: &missingDriver}, adminTok)
		elapsed := time.Since(started)
		var got response.ErrorEnvelope
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != tc.status || got.Error.Code != tc.code || elapsed >= 1500*time.Millisecond {
			t.Errorf("expected %d %s without waiting for driver: got %d %s in %v: %v", tc.status, tc.code, rec.Code, rec.Body.String(), elapsed, err)
		}
	}

	dupPlate := "B 1122 EM"
	_, _ = env.PGPool.Exec(ctx, `UPDATE ambulance_fleets SET operational_status = 'AVAILABLE' WHERE id = $1`, fleetEnv.Data.ID)
	if recDupFleet := doAdminHTTP(t, r, http.MethodPut, "/api/v1/admin/fleets/"+fleetEnv.Data.ID.String(), ambulance.UpdateFleetRequest{VehiclePlateNumber: &dupPlate}, adminTok); recDupFleet.Code != http.StatusConflict {
		t.Fatalf("expected 409 duplicate fleet plate, got %d", recDupFleet.Code)
	}
	newModel := "Hyundai Staria ICU"
	recFleetUpd := doAdminHTTP(t, r, http.MethodPut, "/api/v1/admin/fleets/"+fleetEnv.Data.ID.String(), ambulance.UpdateFleetRequest{ModelName: &newModel}, adminTok)
	if recFleetUpd.Code != http.StatusOK {
		t.Fatalf("expected 200 update fleet, got %d body=%s", recFleetUpd.Code, recFleetUpd.Body.String())
	}
	recFleetDel := doAdminHTTP(t, r, http.MethodDelete, "/api/v1/admin/fleets/"+fleetEnv.Data.ID.String(), nil, adminTok)
	if recFleetDel.Code != http.StatusOK {
		t.Fatalf("expected 200 soft deactivate fleet, got %d body=%s", recFleetDel.Code, recFleetDel.Body.String())
	}
	recFleetsList := doAdminHTTP(t, r, http.MethodGet, "/api/v1/admin/fleets", nil, adminTok)
	if recFleetsList.Code != http.StatusOK {
		t.Fatalf("expected 200 list fleets, got %d", recFleetsList.Code)
	}
}
