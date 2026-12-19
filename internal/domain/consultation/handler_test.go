package consultation_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/domain/consultation"
	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/platform/realtime"
	"github.com/bridge-care/backend/internal/testutil"
)

func signConsultationTestJWT(t *testing.T, secret, userID string, providerID *string, role string, verified bool) string {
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

func doConsultationHTTP(t *testing.T, r http.Handler, method, path string, body any, bearer string) *httptest.ResponseRecorder {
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

func setupConsultationRouter(t *testing.T, env *testutil.TestEnv) (*chi.Mux, *consultation.Hub, string) {
	t.Helper()
	if err := database.SeedAll(context.Background(), env.PGPool); err != nil {
		t.Fatalf("seed db error: %v", err)
	}
	cfg := &config.Config{
		AllowedOrigins: []string{"http://localhost:5173"},
		TURNURLs:       []string{"turn:turn.bridgecare.local:3478?transport=udp"},
		TURNSecret:     "turn-test-secret",
		TURNTTLSeconds: 600,
	}
	secret := "consult-handler-test-secret"
	broker := realtime.NewBroker(env.RedisClient)
	svc := consultation.NewService(consultation.NewRepository(env.PGPool), env.RedisClient, &stubPaymentInitiator{}, broker, cfg)
	svc.SetAuditLogger(audit.NewAuditService(env.PGPool))
	hub := consultation.NewHub(svc, broker, cfg.AllowedOrigins)
	go hub.Run()
	t.Cleanup(hub.Stop)

	r := chi.NewRouter()
	r.Use(middleware.Logger)
	consultation.NewHandler(svc, hub).RegisterRoutes(r, middleware.Authenticate(secret))
	return r, hub, secret
}

func TestConsultationHandlerSecurityLifecycleAndSummaryGrace(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	r, _, secret := setupConsultationRouter(t, env)
	ctx := context.Background()

	patientID := "60000000-0000-0000-0000-000000000006"
	otherPatientID := uuid.NewString()
	doctorUserID := "20000000-0000-0000-0000-000000000002"
	doctorProviderID := "21000000-0000-0000-0000-000000000002"

	patientTok := signConsultationTestJWT(t, secret, patientID, nil, "PATIENT", false)
	otherTok := signConsultationTestJWT(t, secret, otherPatientID, nil, "PATIENT", false)
	doctorTok := signConsultationTestJWT(t, secret, doctorUserID, &doctorProviderID, "DOCTOR", true)

	mondayTen := jakartaWeekdayDateTime(time.Monday, 10)
	createRec := doConsultationHTTP(t, r, http.MethodPost, "/api/v1/consultations", consultation.CreateConsultationRequest{
		DoctorID: uuid.MustParse(doctorProviderID), ScheduledStart: &mondayTen,
	}, patientTok)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 create consultation, got %d body=%s", createRec.Code, createRec.Body.String())
	}
	var createEnv struct {
		Data consultation.CreateConsultationResponse `json:"data"`
	}
	_ = json.NewDecoder(createRec.Body).Decode(&createEnv)
	cID := createEnv.Data.ConsultationID.String()

	if rec := doConsultationHTTP(t, r, http.MethodPost, "/api/v1/consultations/"+cID+"/ws-ticket", nil, patientTok); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 rejecting ws-ticket during PENDING_PAYMENT, got %d", rec.Code)
	}
	if rec := doConsultationHTTP(t, r, http.MethodGet, "/api/v1/consultations/"+cID, nil, otherTok); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 IDOR on GET /consultations/{id}, got %d", rec.Code)
	}
	if rec := doConsultationHTTP(t, r, http.MethodGet, "/api/v1/consultations/"+cID+"/messages", nil, otherTok); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 IDOR on GET /messages, got %d", rec.Code)
	}

	_, _ = env.PGPool.Exec(ctx, "UPDATE consultations SET status = 'PAID_WAITING_DOCTOR' WHERE id = $1", cID)

	if rec := doConsultationHTTP(t, r, http.MethodGet, "/api/v1/consultations", nil, doctorTok); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on doctor GET /consultations, got %d body=%s", rec.Code, rec.Body.String())
	} else if !strings.Contains(rec.Body.String(), cID) {
		t.Fatalf("expected doctor list to match claims.ProviderID and include %s", cID)
	}

	if rec := doConsultationHTTP(t, r, http.MethodPost, "/api/v1/consultations/"+cID+"/ws-ticket", nil, doctorTok); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 ws-ticket for assigned doctor, got %d body=%s", rec.Code, rec.Body.String())
	}

	iceRec := doConsultationHTTP(t, r, http.MethodGet, "/api/v1/consultations/"+cID+"/ice-servers", nil, patientTok)
	if iceRec.Code != http.StatusOK || !strings.Contains(iceRec.Body.String(), "turn:turn.bridgecare.local") {
		t.Fatalf("expected 200 ICE servers with TURN credential, got %d body=%s", iceRec.Code, iceRec.Body.String())
	}
	if denyIce := doConsultationHTTP(t, r, http.MethodGet, "/api/v1/consultations/"+cID+"/ice-servers", nil, otherTok); denyIce.Code != http.StatusForbidden {
		t.Fatalf("expected 403 non-participant ICE server request, got %d", denyIce.Code)
	}

	_, _ = env.PGPool.Exec(ctx, "UPDATE consultations SET status = 'ACTIVE', actual_started_at = NOW() - INTERVAL '10 minutes' WHERE id = $1", cID)
	if rec := doConsultationHTTP(t, r, http.MethodPost, "/api/v1/consultations/"+cID+"/summary", consultation.FileSummaryRequest{
		MedicalSummary: "Terlalu awal",
	}, doctorTok); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 filing summary early during ACTIVE session, got %d", rec.Code)
	}

	_, _ = env.PGPool.Exec(ctx, "UPDATE consultations SET actual_started_at = NOW() - INTERVAL '1790 seconds' WHERE id = $1", cID)
	if rec := doConsultationHTTP(t, r, http.MethodPost, "/api/v1/consultations/"+cID+"/summary", consultation.FileSummaryRequest{
		MedicalSummary: "Selesai di jendela toleransi 15 detik",
	}, doctorTok); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 filing summary inside 15s grace window, got %d body=%s", rec.Code, rec.Body.String())
	}
	if endedIce := doConsultationHTTP(t, r, http.MethodGet, "/api/v1/consultations/"+cID+"/ice-servers", nil, patientTok); endedIce.Code != http.StatusConflict {
		t.Fatalf("expected 409 ICE server request on ended session, got %d", endedIce.Code)
	}
}

func TestConsultationWebSocketCheckOriginPureJSONAndEarlyEnd(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	r, hub, secret := setupConsultationRouter(t, env)
	ctx := context.Background()

	patientID := uuid.MustParse("60000000-0000-0000-0000-000000000006")
	doctorUserID := uuid.MustParse("20000000-0000-0000-0000-000000000002")
	doctorProviderID := uuid.MustParse("21000000-0000-0000-0000-000000000002")
	docProvStr := doctorProviderID.String()

	cID := uuid.New()
	_, err := env.PGPool.Exec(ctx, `
		INSERT INTO consultations (id, consultation_code, patient_id, doctor_id, max_duration_seconds, price, status)
		VALUES ($1, $2, $3, $4, 1800, $5, 'PAID_WAITING_DOCTOR')
	`, cID, "TC-WS-"+cID.String()[:8], patientID, doctorProviderID, decimal.NewFromInt(150000))
	if err != nil {
		t.Fatalf("insert consultation error: %v", err)
	}

	patientTok := signConsultationTestJWT(t, secret, patientID.String(), nil, "PATIENT", false)
	doctorTok := signConsultationTestJWT(t, secret, doctorUserID.String(), &docProvStr, "DOCTOR", true)

	srv := httptest.NewServer(r)
	defer srv.Close()
	wsBase := "ws" + strings.TrimPrefix(srv.URL, "http")

	pTicket := fetchTicket(t, r, cID.String(), patientTok)
	dTicket := fetchTicket(t, r, cID.String(), doctorTok)

	evilHeader := http.Header{}
	evilHeader.Set("Origin", "https://evil.example.com")
	if _, resp, err := websocket.DefaultDialer.Dial(wsBase+"/ws/consultations?ticket="+pTicket, evilHeader); err == nil || (resp != nil && resp.StatusCode != http.StatusForbidden) {
		t.Fatalf("expected 403 CheckOrigin rejection for evil origin, err=%v resp=%v", err, resp)
	}
	pTicket = fetchTicket(t, r, cID.String(), patientTok)

	allowedHeader := http.Header{}
	allowedHeader.Set("Origin", "http://localhost:5173")
	pConn, _, err := websocket.DefaultDialer.Dial(wsBase+"/ws/consultations?ticket="+pTicket, allowedHeader)
	if err != nil {
		t.Fatalf("patient ws dial error: %v", err)
	}
	defer func() { _ = pConn.Close() }()

	dConn, _, err := websocket.DefaultDialer.Dial(wsBase+"/ws/consultations?ticket="+dTicket, allowedHeader)
	if err != nil {
		t.Fatalf("doctor ws dial error: %v", err)
	}
	defer func() { _ = dConn.Close() }()

	var wg sync.WaitGroup
	wg.Add(1)
	receivedJSON := make(chan string, 1)
	go func() {
		defer wg.Done()
		_ = dConn.SetReadDeadline(time.Now().Add(5 * time.Second))
		for {
			_, raw, readErr := dConn.ReadMessage()
			if readErr != nil {
				return
			}
			txt := string(raw)
			if strings.Contains(txt, "SEND_MESSAGE") {
				receivedJSON <- txt
				return
			}
		}
	}()

	time.Sleep(150 * time.Millisecond)
	_ = pConn.WriteJSON(map[string]any{
		"event": "SEND_MESSAGE",
		"data": map[string]any{
			"content":      "Keluhan pusing sejak pagi",
			"message_type": "TEXT",
		},
	})

	select {
	case msg := <-receivedJSON:
		if strings.Contains(msg, `"data":"`) {
			t.Fatalf("expected pure JSON object in WS data without Base64 string encoding, got %s", msg)
		}
		var parsed struct {
			Event string         `json:"event"`
			Data  map[string]any `json:"data"`
		}
		if err := json.Unmarshal([]byte(msg), &parsed); err != nil {
			t.Fatalf("expected nested JSON object data, unmarshal error: %v raw=%s", err, msg)
		}
	case <-time.After(4 * time.Second):
		t.Fatalf("timed out waiting for doctor to receive chat message")
	}
	wg.Wait()

	endRec := doConsultationHTTP(t, r, http.MethodPost, "/api/v1/consultations/"+cID.String()+"/end", nil, doctorTok)
	if endRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on doctor POST /end, got %d body=%s", endRec.Code, endRec.Body.String())
	}

	_ = pConn.SetReadDeadline(time.Now().Add(4 * time.Second))
	foundClose1000 := false
	for {
		_, _, readErr := pConn.ReadMessage()
		if readErr != nil {
			if websocket.IsCloseError(readErr, websocket.CloseNormalClosure) {
				foundClose1000 = true
			}
			break
		}
	}
	if !foundClose1000 {
		t.Fatalf("expected WebSocket close code 1000 after doctor early end")
	}

	if rec := doConsultationHTTP(t, r, http.MethodGet, "/api/v1/doctors/bad-uuid/schedules", nil, patientTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad doctor uuid, got %d", rec.Code)
	}
	if rec := doConsultationHTTP(t, r, http.MethodGet, "/api/v1/doctors/"+doctorProviderID.String()+"/schedules?date=bad-date", nil, patientTok); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 invalid schedule date, got %d", rec.Code)
	}
	if rec := doConsultationHTTP(t, r, http.MethodGet, "/api/v1/doctors/"+doctorProviderID.String()+"/schedules", nil, patientTok); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 get doctor schedules, got %d", rec.Code)
	}
	if rec := doConsultationHTTP(t, r, http.MethodPut, "/api/v1/doctors/me/schedules", consultation.UpsertDoctorSchedulesRequest{
		Schedules: []consultation.UpsertScheduleItem{{DayOfWeek: 1, StartTime: "08:00", EndTime: "12:00", MaxQuota: 4, IsActive: true}},
	}, patientTok); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 non-doctor updating schedules, got %d", rec.Code)
	}
	if rec := doConsultationHTTP(t, r, http.MethodPut, "/api/v1/doctors/me/schedules", "not-json", doctorTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad schedule JSON, got %d", rec.Code)
	}
	if rec := doConsultationHTTP(t, r, http.MethodPut, "/api/v1/doctors/me/schedules", consultation.UpsertDoctorSchedulesRequest{
		Schedules: []consultation.UpsertScheduleItem{{DayOfWeek: 2, StartTime: "09:00", EndTime: "15:00", MaxQuota: 6, IsActive: true}},
	}, doctorTok); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 doctor update schedules, got %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doConsultationHTTP(t, r, http.MethodGet, "/api/v1/consultations/"+cID.String(), nil, patientTok); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 get consultation detail, got %d", rec.Code)
	}
	if rec := doConsultationHTTP(t, r, http.MethodGet, "/api/v1/consultations/"+cID.String()+"/messages", nil, patientTok); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Keluhan pusing") {
		t.Fatalf("expected 200 consultation messages, got %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doConsultationHTTP(t, r, http.MethodPost, "/api/v1/consultations/"+cID.String()+"/end", nil, doctorTok); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 ending already-ended consultation, got %d", rec.Code)
	}
	if rec := doConsultationHTTP(t, r, http.MethodPost, "/api/v1/consultations/bad-id/end", nil, doctorTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad uuid end consultation, got %d", rec.Code)
	}
	if rec := doConsultationHTTP(t, r, http.MethodPost, "/api/v1/consultations", "bad-json", patientTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad consultation JSON, got %d", rec.Code)
	}
	if rec := doConsultationHTTP(t, r, http.MethodPost, "/api/v1/consultations", consultation.CreateConsultationRequest{DoctorID: uuid.New()}, patientTok); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 unknown doctor, got %d", rec.Code)
	}
	unverifiedDocUserID := uuid.New()
	unverifiedDocProvID := uuid.New()
	_, _ = env.PGPool.Exec(ctx, `INSERT INTO users (id, email, password_hash, full_name, phone_number, role, is_active) VALUES ($1, $2, 'xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx', 'Dr. Pending', $3, 'DOCTOR', TRUE)`, unverifiedDocUserID, "doc.pending."+unverifiedDocUserID.String()[:8]+"@bridgecare.id", "+62819"+unverifiedDocUserID.String()[:7])
	_, _ = env.PGPool.Exec(ctx, `INSERT INTO healthcare_providers (id, user_id, str_number, sip_number, specialization, hourly_rate, is_verified, verification_status) VALUES ($1, $2, $3, $4, 'Umum', 120000, FALSE, 'PENDING')`, unverifiedDocProvID, unverifiedDocUserID, "STR-PEND-"+unverifiedDocProvID.String()[:8], "SIP-PEND-"+unverifiedDocProvID.String()[:8])
	if rec := doConsultationHTTP(t, r, http.MethodPost, "/api/v1/consultations", consultation.CreateConsultationRequest{DoctorID: unverifiedDocProvID}, patientTok); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 unverified provider, got %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doConsultationHTTP(t, r, http.MethodGet, "/api/v1/consultations/bad-id", nil, patientTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad consultation id, got %d", rec.Code)
	}
	if rec := doConsultationHTTP(t, r, http.MethodGet, "/api/v1/consultations/"+uuid.NewString(), nil, patientTok); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 missing consultation, got %d", rec.Code)
	}
	if rec := doConsultationHTTP(t, r, http.MethodGet, "/api/v1/consultations/bad-id/messages", nil, patientTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad messages id, got %d", rec.Code)
	}
	if rec := doConsultationHTTP(t, r, http.MethodGet, "/api/v1/consultations", nil, patientTok); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 patient list consultations, got %d", rec.Code)
	}
	unmappedTok := signConsultationTestJWT(t, secret, uuid.NewString(), nil, "UNKNOWN_ROLE", false)
	if rec := doConsultationHTTP(t, r, http.MethodGet, "/api/v1/consultations", nil, unmappedTok); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 empty list for unmapped role consultations, got %d", rec.Code)
	}
	if rec := doConsultationHTTP(t, r, http.MethodPost, "/api/v1/consultations/"+cID.String()+"/end", nil, patientTok); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 patient ending consultation, got %d", rec.Code)
	}
	if rec := doConsultationHTTP(t, r, http.MethodPost, "/api/v1/consultations/"+cID.String()+"/summary", "bad-json", doctorTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad summary JSON, got %d", rec.Code)
	}
	if rec := doConsultationHTTP(t, r, http.MethodPost, "/api/v1/consultations/"+cID.String()+"/summary", consultation.FileSummaryRequest{
		MedicalSummary: "   ",
	}, doctorTok); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 empty medical summary, got %d", rec.Code)
	}
	if rec := doConsultationHTTP(t, r, http.MethodPost, "/api/v1/consultations/"+cID.String()+"/summary", consultation.FileSummaryRequest{
		MedicalSummary: "Diagnosa akhir", PrescriptionData: map[string]any{"drug": "Paracetamol"},
	}, patientTok); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 patient filing summary, got %d", rec.Code)
	}
	if _, resp, err := websocket.DefaultDialer.Dial(wsBase+"/ws/consultations", allowedHeader); err == nil || (resp != nil && resp.StatusCode != http.StatusUnauthorized) {
		t.Fatalf("expected 401 missing ticket rejection")
	}
	if rec := doConsultationHTTP(t, r, http.MethodPost, "/api/v1/consultations/bad-id/ws-ticket", nil, patientTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad ws-ticket id, got %d", rec.Code)
	}
	if rec := doConsultationHTTP(t, r, http.MethodPost, "/api/v1/consultations/bad-id/summary", nil, doctorTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad summary id, got %d", rec.Code)
	}
	hDirect := consultation.NewHandler(nil, nil)
	recNoClaims := doConsultationHTTP(t, http.HandlerFunc(hDirect.ListConsultations), http.MethodGet, "/api/v1/consultations", nil, "")
	if recNoClaims.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 missing claims, got %d", recNoClaims.Code)
	}
	badUserReq := httptest.NewRequest(http.MethodGet, "/api/v1/consultations", nil)
	badUserReq = badUserReq.WithContext(context.WithValue(badUserReq.Context(), middleware.UserContextKey, &middleware.UserClaims{UserID: "not-uuid", Role: "PATIENT"}))
	badUserRec := httptest.NewRecorder()
	hDirect.ListConsultations(badUserRec, badUserReq)
	if badUserRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 invalid user_id claim, got %d", badUserRec.Code)
	}
	if _, resp, err := websocket.DefaultDialer.Dial(wsBase+"/ws/consultations?token=bad-jwt", allowedHeader); err == nil || (resp != nil && resp.StatusCode != http.StatusForbidden) {
		t.Fatalf("expected 403 query jwt rejection")
	}
	if _, resp, err := websocket.DefaultDialer.Dial(wsBase+"/ws/consultations?ticket=bad-ticket", allowedHeader); err == nil || (resp != nil && resp.StatusCode != http.StatusUnauthorized) {
		t.Fatalf("expected 401 bad ticket rejection")
	}

	cID2 := uuid.New()
	_, _ = env.PGPool.Exec(ctx, `INSERT INTO consultations (id, consultation_code, patient_id, doctor_id, max_duration_seconds, price, status) VALUES ($1, $2, $3, $4, 1800, 150000, 'PAID_WAITING_DOCTOR')`, cID2, "TC-SIG-"+cID2.String()[:8], patientID, doctorProviderID)
	t2 := fetchTicket(t, r, cID2.String(), patientTok)
	sigConn, _, err := websocket.DefaultDialer.Dial(wsBase+"/ws/consultations?ticket="+t2, allowedHeader)
	if err == nil {
		_ = sigConn.WriteJSON(map[string]any{"event": "WEBRTC_SIGNAL", "data": map[string]any{"type": "OFFER"}})
		time.Sleep(50 * time.Millisecond)
		hub.Stop()
		time.Sleep(30 * time.Millisecond)
		_ = sigConn.Close()
	}
}

func fetchTicket(t *testing.T, r http.Handler, cID, token string) string {
	t.Helper()
	rec := doConsultationHTTP(t, r, http.MethodPost, "/api/v1/consultations/"+cID+"/ws-ticket", nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("fetch ticket failed code=%d body=%s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data consultation.WSTicketResponse `json:"data"`
	}
	_ = json.NewDecoder(rec.Body).Decode(&env)
	return env.Data.Ticket
}
