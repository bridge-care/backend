package ambulance_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"

	"github.com/bridge-care/backend/internal/domain/ambulance"
	"github.com/bridge-care/backend/internal/domain/payment"
	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/platform/realtime"
	"github.com/bridge-care/backend/internal/testutil"
)

func signAmbTestJWT(t *testing.T, secret, userID, role string) string {
	t.Helper()
	claims := &middleware.UserClaims{
		UserID:    userID,
		Role:      role,
		TokenType: "access",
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

func doAmbHTTP(t *testing.T, r http.Handler, method, path string, body any, bearer string) *httptest.ResponseRecorder {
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

func TestAmbulanceHandlerEndpointsIDORAndLiveWebSocket(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	ctx := context.Background()
	if err := database.SeedAll(ctx, env.PGPool); err != nil {
		t.Fatalf("seed db error: %v", err)
	}

	cfg := &config.Config{
		AllowedOrigins:    []string{"http://localhost:5173"},
		MidtransServerKey: "amb-handler-test-key",
	}
	secret := "amb-handler-jwt-secret"
	broker := realtime.NewBroker(env.RedisClient)
	paySvc := payment.NewService(payment.NewRepository(env.PGPool), cfg, env.RedisClient, &stubAmbulanceSnap{})
	svc := ambulance.NewService(ambulance.NewRepository(env.PGPool), env.RedisClient, paySvc, broker, cfg)
	svc.SetAuditLogger(audit.NewAuditService(env.PGPool))
	hub := ambulance.NewHub(svc, broker, cfg.AllowedOrigins)
	go hub.Run()
	t.Cleanup(hub.Stop)

	r := chi.NewRouter()
	r.Use(middleware.Logger)
	ambulance.NewHandler(svc, hub).RegisterRoutes(r, middleware.Authenticate(secret))

	patientID := "60000000-0000-0000-0000-000000000006"
	otherPatientID := uuid.NewString()
	driver1ID := "40000000-0000-0000-0000-000000000004"
	dispatcherID := "55000000-0000-0000-0000-000000000055"

	patientTok := signAmbTestJWT(t, secret, patientID, "PATIENT")
	otherTok := signAmbTestJWT(t, secret, otherPatientID, "PATIENT")
	driver1Tok := signAmbTestJWT(t, secret, driver1ID, "AMBULANCE_DRIVER")
	dispatcherTok := signAmbTestJWT(t, secret, dispatcherID, "DISPATCHER")

	createRec := doAmbHTTP(t, r, http.MethodPost, "/api/v1/ambulance/requests", ambulance.CreateAmbulanceRequest{
		PickupAddress:   "Jl. Thamrin No. 5, Jakarta Pusat",
		PickupLatitude:  -6.1912,
		PickupLongitude: 106.8415,
	}, patientTok)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 create ambulance request, got %d body=%s", createRec.Code, createRec.Body.String())
	}
	var createEnv struct {
		Data ambulance.CreateAmbulanceResponse `json:"data"`
	}
	_ = json.NewDecoder(createRec.Body).Decode(&createEnv)
	reqID := createEnv.Data.RequestID

	if rec := doAmbHTTP(t, r, http.MethodGet, "/api/v1/ambulance/requests/"+reqID.String(), nil, otherTok); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 IDOR on GET request, got %d", rec.Code)
	}
	if rec := doAmbHTTP(t, r, http.MethodGet, "/api/v1/ambulance/fleets", nil, patientTok); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for patient GET /fleets, got %d", rec.Code)
	}
	if rec := doAmbHTTP(t, r, http.MethodGet, "/api/v1/ambulance/fleets", nil, dispatcherTok); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for dispatcher GET /fleets, got %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doAmbHTTP(t, r, http.MethodGet, "/api/v1/ambulance/requests", nil, patientTok); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for patient GET /requests, got %d", rec.Code)
	}
	if rec := doAmbHTTP(t, r, http.MethodPost, "/api/v1/ambulance/driver/location", ambulance.DriverLocationRequest{
		Latitude: -6.19, Longitude: 106.84,
	}, patientTok); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for patient submitting driver location, got %d", rec.Code)
	}

	srv := httptest.NewServer(r)
	defer srv.Close()
	wsBase := "ws" + strings.TrimPrefix(srv.URL, "http")

	pTicket := fetchAmbTicket(t, r, &reqID, patientTok)
	radarTicket := fetchAmbTicket(t, r, nil, dispatcherTok)

	evilHeader := http.Header{}
	evilHeader.Set("Origin", "https://attacker.example")
	if _, resp, err := websocket.DefaultDialer.Dial(wsBase+"/ws/ambulance?ticket="+pTicket, evilHeader); err == nil || (resp != nil && resp.StatusCode != http.StatusForbidden) {
		t.Fatalf("expected 403 CheckOrigin rejection, err=%v", err)
	}
	pTicket = fetchAmbTicket(t, r, &reqID, patientTok)

	allowedHeader := http.Header{}
	allowedHeader.Set("Origin", "http://localhost:5173")
	pConn, _, err := websocket.DefaultDialer.Dial(wsBase+"/ws/ambulance?ticket="+pTicket, allowedHeader)
	if err != nil {
		t.Fatalf("patient ws dial error: %v", err)
	}
	defer func() { _ = pConn.Close() }()

	radarConn, _, err := websocket.DefaultDialer.Dial(wsBase+"/ws/ambulance?ticket="+radarTicket, allowedHeader)
	if err != nil {
		t.Fatalf("radar ws dial error: %v", err)
	}
	defer func() { _ = radarConn.Close() }()

	time.Sleep(100 * time.Millisecond)
	locRec := doAmbHTTP(t, r, http.MethodPost, "/api/v1/ambulance/driver/location", ambulance.DriverLocationRequest{
		Latitude: -6.1930, Longitude: 106.8410,
	}, driver1Tok)
	if locRec.Code != http.StatusOK {
		t.Fatalf("expected 200 driver location, got %d body=%s", locRec.Code, locRec.Body.String())
	}

	_ = pConn.SetReadDeadline(time.Now().Add(4 * time.Second))
	_, pRaw, err := pConn.ReadMessage()
	if err != nil || !strings.Contains(string(pRaw), "LOCATION_UPDATED") || strings.Contains(string(pRaw), `"data":"`) {
		t.Fatalf("expected patient LOCATION_UPDATED pure JSON, got %q err=%v", string(pRaw), err)
	}

	_ = radarConn.SetReadDeadline(time.Now().Add(4 * time.Second))
	_, rRaw, err := radarConn.ReadMessage()
	if err != nil || !strings.Contains(string(rRaw), "LOCATION_UPDATED") {
		t.Fatalf("expected dispatcher radar LOCATION_UPDATED, got %q err=%v", string(rRaw), err)
	}

	if rec := doAmbHTTP(t, r, http.MethodGet, "/api/v1/ambulance/requests/"+reqID.String(), nil, patientTok); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 owner GET request, got %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doAmbHTTP(t, r, http.MethodGet, "/api/v1/ambulance/requests/invalid-uuid", nil, patientTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 invalid uuid GET request, got %d", rec.Code)
	}
	if rec := doAmbHTTP(t, r, http.MethodPost, "/api/v1/ambulance/requests", "bad-json", patientTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad JSON POST request, got %d", rec.Code)
	}
	if rec := doAmbHTTP(t, r, http.MethodPost, "/api/v1/ambulance/requests", ambulance.CreateAmbulanceRequest{
		PickupAddress: "Bandung", PickupLatitude: -6.91, PickupLongitude: 107.61,
	}, patientTok); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 out of service area, got %d", rec.Code)
	}
	if rec := doAmbHTTP(t, r, http.MethodPost, "/api/v1/ambulance/ws-ticket", nil, patientTok); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 patient missing request_id on ws-ticket, got %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doAmbHTTP(t, r, http.MethodPatch, "/api/v1/ambulance/requests/"+reqID.String()+"/status", ambulance.UpdateStatusRequest{Status: "EN_ROUTE_PICKUP"}, otherTok); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 unauthorized status transition, got %d", rec.Code)
	}
	if rec := doAmbHTTP(t, r, http.MethodPatch, "/api/v1/ambulance/requests/"+reqID.String()+"/status", "bad-json", driver1Tok); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad JSON PATCH status, got %d", rec.Code)
	}
	for _, st := range []string{"EN_ROUTE_PICKUP", "ON_SCENE", "EN_ROUTE_HOSPITAL", "ARRIVED_HOSPITAL"} {
		rec := doAmbHTTP(t, r, http.MethodPatch, "/api/v1/ambulance/requests/"+reqID.String()+"/status", ambulance.UpdateStatusRequest{Status: st}, driver1Tok)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 status transition to %s, got %d body=%s", st, rec.Code, rec.Body.String())
		}
	}
	if rec := doAmbHTTP(t, r, http.MethodPatch, "/api/v1/ambulance/requests/"+reqID.String()+"/status", ambulance.UpdateStatusRequest{Status: "ON_SCENE"}, driver1Tok); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 invalid reverse status transition, got %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doAmbHTTP(t, r, http.MethodPatch, "/api/v1/ambulance/requests/"+uuid.NewString()+"/status", ambulance.UpdateStatusRequest{Status: "CANCELLED"}, dispatcherTok); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 unknown ambulance request, got %d", rec.Code)
	}
	if rec := doAmbHTTP(t, r, http.MethodGet, "/api/v1/ambulance/requests?page=0&limit=999", nil, driver1Tok); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 driver list requests, got %d", rec.Code)
	}
	if rec := doAmbHTTP(t, r, http.MethodGet, "/api/v1/ambulance/requests?status=COMPLETED", nil, dispatcherTok); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 dispatcher list requests, got %d", rec.Code)
	}
	if rec := doAmbHTTP(t, r, http.MethodGet, "/api/v1/ambulance/requests/"+reqID.String(), nil, driver1Tok); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 assigned driver GET request, got %d", rec.Code)
	}
	if rec := doAmbHTTP(t, r, http.MethodGet, "/api/v1/ambulance/requests/"+uuid.NewString(), nil, dispatcherTok); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 missing ambulance request, got %d", rec.Code)
	}
	if _, resp, err := websocket.DefaultDialer.Dial(wsBase+"/ws/ambulance?token=bad-jwt", allowedHeader); err == nil || (resp != nil && resp.StatusCode != http.StatusForbidden) {
		t.Fatalf("expected 403 token query param rejection")
	}
	if _, resp, err := websocket.DefaultDialer.Dial(wsBase+"/ws/ambulance?ticket=unknown", allowedHeader); err == nil || (resp != nil && resp.StatusCode != http.StatusUnauthorized) {
		t.Fatalf("expected 401 unknown ticket rejection")
	}

	cancelRec := doAmbHTTP(t, r, http.MethodPost, "/api/v1/ambulance/requests", ambulance.CreateAmbulanceRequest{
		PickupAddress: "Jl. Thamrin Cancel", PickupLatitude: -6.1912, PickupLongitude: 106.8415,
	}, patientTok)
	if cancelRec.Code == http.StatusCreated {
		var ce struct {
			Data ambulance.CreateAmbulanceResponse `json:"data"`
		}
		_ = json.NewDecoder(cancelRec.Body).Decode(&ce)
		if cRec := doAmbHTTP(t, r, http.MethodPatch, "/api/v1/ambulance/requests/"+ce.Data.RequestID.String()+"/status", ambulance.UpdateStatusRequest{Status: "CANCELLED"}, patientTok); cRec.Code != http.StatusOK {
			t.Fatalf("expected 200 patient cancel request, got %d body=%s", cRec.Code, cRec.Body.String())
		}
	}
	if eta := ambulance.EstimateETAMinutes(0); eta != 1 {
		t.Fatalf("expected min ETA 1, got %d", eta)
	}
	if _, resp, err := websocket.DefaultDialer.Dial(wsBase+"/ws/ambulance", allowedHeader); err == nil || (resp != nil && resp.StatusCode != http.StatusUnauthorized) {
		t.Fatalf("expected 401 missing ambulance ticket rejection")
	}
	if rec := doAmbHTTP(t, r, http.MethodPost, "/api/v1/ambulance/driver/location", "bad-json", driver1Tok); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad driver location JSON, got %d", rec.Code)
	}
	if rec := doAmbHTTP(t, r, http.MethodPatch, "/api/v1/ambulance/requests/bad-id/status", ambulance.UpdateStatusRequest{Status: "CANCELLED"}, dispatcherTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad status request uuid, got %d", rec.Code)
	}
	if rec := doAmbHTTP(t, r, http.MethodPost, "/api/v1/ambulance/ws-ticket", "bad-json", dispatcherTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad ws-ticket JSON, got %d", rec.Code)
	}
	nurseTok := signAmbTestJWT(t, secret, uuid.NewString(), "NURSE")
	if rec := doAmbHTTP(t, r, http.MethodGet, "/api/v1/ambulance/requests", nil, nurseTok); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 unpermitted role GET /requests, got %d", rec.Code)
	}
	hDirect := ambulance.NewHandler(nil, nil)
	if recNo := doAmbHTTP(t, http.HandlerFunc(hDirect.ListFleets), http.MethodGet, "/api/v1/ambulance/fleets", nil, ""); recNo.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 missing claims, got %d", recNo.Code)
	}
	badAmbReq := httptest.NewRequest(http.MethodGet, "/api/v1/ambulance/fleets", nil)
	badAmbReq = badAmbReq.WithContext(context.WithValue(badAmbReq.Context(), middleware.UserContextKey, &middleware.UserClaims{UserID: "not-uuid", Role: "ADMIN"}))
	badAmbRec := httptest.NewRecorder()
	hDirect.ListFleets(badAmbRec, badAmbReq)
	if badAmbRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 invalid user_id claim, got %d", badAmbRec.Code)
	}
	_ = pConn.Close()
	time.Sleep(30 * time.Millisecond)
	hub.Stop()
}

func fetchAmbTicket(t *testing.T, r http.Handler, reqID *uuid.UUID, token string) string {
	t.Helper()
	var body any
	if reqID != nil {
		body = ambulance.AmbulanceWSTicketRequest{RequestID: reqID}
	}
	rec := doAmbHTTP(t, r, http.MethodPost, "/api/v1/ambulance/ws-ticket", body, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("fetch ambulance ticket failed code=%d body=%s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data ambulance.AmbulanceWSTicketResponse `json:"data"`
	}
	_ = json.NewDecoder(rec.Body).Decode(&env)
	return env.Data.Ticket
}
