package consultation

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"

	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/platform/realtime"
	"github.com/bridge-care/backend/internal/platform/sessionstate"
	"github.com/bridge-care/backend/internal/platform/token"
	"github.com/bridge-care/backend/internal/platform/token/tokentest"
	"github.com/bridge-care/backend/internal/testutil"
)

func TestConsultationTicketExpiresWithSessionOrRoom(t *testing.T) {
	for _, reason := range []string{"logout", "consultation ended"} {
		t.Run(reason, func(t *testing.T) {
			env, hub, id, claims := newLifecycleRoom(t)
			server := startPresenceServer(t, hub)
			url := lifecycleURL(t, hub, server, id, claims)
			if reason == "logout" {
				if err := sessionstate.New(env.RedisClient).RevokeSession(t.Context(), claims.SessionID, time.Minute); err != nil {
					t.Fatal(err)
				}
			} else {
				endLifecycleRoom(t, env, id)
			}
			conn, resp, err := websocket.DefaultDialer.DialContext(t.Context(), url, nil)
			if conn != nil {
				_ = conn.Close()
			}
			if err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("ticket accepted after %s: response=%v, error=%v", reason, resp, err)
			}
		})
	}
}

func TestConsultationConnectionClosesOnlyRevokedSession(t *testing.T) {
	env, hub, id, claims := newLifecycleRoom(t)
	hub.connectionCheck = 20 * time.Millisecond
	server := startPresenceServer(t, hub)
	revokedSession := claims.SessionID
	revoked := dialPresence(t, lifecycleURL(t, hub, server, id, claims))
	doctor := doctorLifecycleClaims(t, env, id)
	other := dialPresence(t, lifecycleURL(t, hub, server, id, doctor))
	claims.SessionID = uuid.NewString()
	sameUser := dialPresence(t, lifecycleURL(t, hub, server, id, claims))
	waitRoomClients(t, hub, id, 3)
	if err := sessionstate.New(env.RedisClient).RevokeSession(t.Context(), revokedSession, time.Minute); err != nil {
		t.Fatal(err)
	}
	assertLifecycleClose(t, revoked, websocket.ClosePolicyViolation)
	assertLifecycleProbe(t, hub, id, other, sameUser)
}

func TestConsultationConnectionClosesWithoutRedisTermination(t *testing.T) {
	env, hub, id, claims := newLifecycleRoom(t)
	hub.connectionCheck = 20 * time.Millisecond
	conn := dialPresence(t, lifecycleURL(t, hub, startPresenceServer(t, hub), id, claims))
	waitRoomClients(t, hub, id, 1)
	endLifecycleRoom(t, env, id)
	var frame outboundWSEvent
	readLifecycleEvent(t, conn, &frame)
	var data map[string]string
	if err := json.Unmarshal(frame.Data, &data); err != nil || frame.Event != "SESSION_TERMINATED" || data["consultation_id"] != id.String() || data["reason"] == "" || data["message"] == "" {
		t.Fatalf("termination event = %+v, data = %v, err = %v", frame, data, err)
	}
	assertLifecycleClose(t, conn, websocket.CloseNormalClosure)
}

func TestConsultationMessageAfterEndFailsOnlyForSender(t *testing.T) {
	env, hub, id, claims := newLifecycleRoom(t)
	seedLifecycleSender(t, env, claims.UserID)
	server := startPresenceServer(t, hub)
	sender := dialPresence(t, lifecycleURL(t, hub, server, id, claims))
	claims.SessionID = uuid.NewString()
	peer := dialPresence(t, lifecycleURL(t, hub, server, id, claims))
	other := dialPresence(t, lifecycleURL(t, hub, server, id, doctorLifecycleClaims(t, env, id)))
	waitRoomClients(t, hub, id, 3)
	endLifecycleRoom(t, env, id)
	if err := sender.WriteJSON(map[string]any{"event": "SEND_MESSAGE", "data": map[string]string{"content": "Tidak boleh tersimpan"}}); err != nil {
		t.Fatal(err)
	}
	var frame outboundWSEvent
	readLifecycleEvent(t, sender, &frame)
	if frame.Event != "MESSAGE_FAILED" || string(frame.Data) != `{"code":"SESSION_ENDED","message":"Konsultasi telah berakhir."}` {
		t.Fatalf("failure reply = %+v, data = %s", frame, frame.Data)
	}
	assertNoLifecycleMessages(t, hub, id)
	assertLifecycleProbe(t, hub, id, peer, other)
}

func TestConsultationSaveMessageWaitsForEndingTransaction(t *testing.T) {
	env, hub, id, claims := newLifecycleRoom(t)
	seedLifecycleSender(t, env, claims.UserID)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	tx, err := env.PGPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, `UPDATE consultations SET status = 'CONSULTATION_ENDED' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		result <- hub.service.repo.SaveMessage(ctx, &Message{ID: uuid.New(), ConsultationID: id, SenderID: uuid.MustParse(claims.UserID), MessageType: "TEXT", Content: "Tidak boleh tersimpan", SentAt: time.Now()})
	}()
	waitPresence(t, "penyimpanan pesan tidak menunggu transaksi status", func(ctx context.Context) (bool, error) {
		select {
		case err := <-result:
			t.Fatalf("SaveMessage returned while the ending transaction was open: %v", err)
		default:
		}
		var blocked bool
		err := env.PGPool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid)))`, tx.Conn().PgConn().PID()).Scan(&blocked)
		return blocked, err
	})
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, ErrInvalidSessionState) {
		t.Fatalf("SaveMessage after ending transaction = %v", err)
	}
	assertNoLifecycleMessages(t, hub, id)
}

func newLifecycleRoom(t *testing.T) (*testutil.TestEnv, *Hub, uuid.UUID, token.Claims) {
	t.Helper()
	env := testutil.SetupTestEnv(t)
	id, patient, _ := seedPresenceSession(t, env)
	if _, err := env.PGPool.Exec(t.Context(), `UPDATE consultations SET status = 'ACTIVE', actual_started_at = CURRENT_TIMESTAMP WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	broker := realtime.NewBroker(env.RedisClient)
	hub := NewHub(NewService(NewRepository(env.PGPool), env.RedisClient, nil, broker, &config.Config{}), broker, nil)
	t.Cleanup(hub.Stop)
	return env, hub, id, token.Claims{UserID: patient.String(), Role: "PATIENT", SessionID: uuid.NewString()}
}

func doctorLifecycleClaims(t *testing.T, env *testutil.TestEnv, id uuid.UUID) token.Claims {
	t.Helper()
	var provider string
	if err := env.PGPool.QueryRow(t.Context(), `SELECT doctor_id::text FROM consultations WHERE id = $1`, id).Scan(&provider); err != nil {
		t.Fatal(err)
	}
	return token.Claims{UserID: uuid.NewString(), Role: "DOCTOR", ProviderID: &provider, IsVerified: true, SessionID: uuid.NewString()}
}

func lifecycleURL(t *testing.T, hub *Hub, server *httptest.Server, id uuid.UUID, claims token.Claims) string {
	t.Helper()
	signer, verifier := tokentest.New(t)
	router := chi.NewRouter()
	NewHandler(hub.service, hub).RegisterRoutes(router, middleware.Authenticate(verifier, sessionstate.New(hub.service.redis)))
	req := httptest.NewRequest(http.MethodPost, "/api/v1/consultations/"+id.String()+"/ws-ticket", nil)
	req.Header.Set("Authorization", "Bearer "+tokentest.Access(t, signer, claims))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	var response struct{ Data WSTicketResponse }
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil || response.Data.Ticket == "" || rec.Code != http.StatusOK {
		t.Fatalf("ticket response: status=%d body=%s error=%v", rec.Code, rec.Body.String(), err)
	}
	return "ws" + strings.TrimPrefix(server.URL, "http") + "?ticket=" + response.Data.Ticket
}

func endLifecycleRoom(t *testing.T, env *testutil.TestEnv, id uuid.UUID) {
	t.Helper()
	if _, err := env.PGPool.Exec(t.Context(), `UPDATE consultations SET status = 'CONSULTATION_ENDED' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
}

func seedLifecycleSender(t *testing.T, env *testutil.TestEnv, user string) {
	t.Helper()
	if _, err := env.PGPool.Exec(t.Context(), `INSERT INTO consultation_users (id, role, is_active, full_name, email, phone_number) VALUES ($1, 'PATIENT', TRUE, 'Patient', 'patient@example.net', '0811')`, user); err != nil {
		t.Fatal(err)
	}
}

func waitRoomClients(t *testing.T, hub *Hub, id uuid.UUID, count int) {
	t.Helper()
	waitPresence(t, "koneksi belum terdaftar", func(context.Context) (bool, error) {
		hub.mu.RLock()
		defer hub.mu.RUnlock()
		return len(hub.rooms[id]) == count, nil
	})
}

func assertNoLifecycleMessages(t *testing.T, hub *Hub, id uuid.UUID) {
	t.Helper()
	if messages, err := hub.service.repo.ListMessages(t.Context(), id, 10); err != nil || len(messages) != 0 {
		t.Fatalf("messages after consultation ended: %v, err=%v", messages, err)
	}
}

func readLifecycleEvent(t *testing.T, conn *websocket.Conn, frame *outboundWSEvent) {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := conn.ReadJSON(frame); err != nil {
		t.Fatal(err)
	}
}

func assertLifecycleProbe(t *testing.T, hub *Hub, id uuid.UUID, peers ...*websocket.Conn) {
	t.Helper()
	if err := hub.broker.Publish(t.Context(), "consultation:channel:"+id.String(), uuid.Nil, "PROBE", nil); err != nil {
		t.Fatal(err)
	}
	for _, peer := range peers {
		var frame outboundWSEvent
		readLifecycleEvent(t, peer, &frame)
		if frame.Event != "PROBE" {
			t.Fatalf("peer received %s instead of PROBE", frame.Event)
		}
	}
}

func assertLifecycleClose(t *testing.T, conn *websocket.Conn, code int) {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := conn.ReadMessage(); !websocket.IsCloseError(err, code) {
		t.Fatalf("close code %d expected, got %v", code, err)
	}
}
