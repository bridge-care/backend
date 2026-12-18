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

	iceRec := doConsultationHTTP(t, r, http.MethodGet, "/api/v1/consultations/ice-servers", nil, patientTok)
	if iceRec.Code != http.StatusOK || !strings.Contains(iceRec.Body.String(), "turn:turn.bridgecare.local") {
		t.Fatalf("expected 200 ICE servers with TURN credential, got %d body=%s", iceRec.Code, iceRec.Body.String())
	}
}

func TestConsultationWebSocketCheckOriginPureJSONAndEarlyEnd(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	r, _, secret := setupConsultationRouter(t, env)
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
