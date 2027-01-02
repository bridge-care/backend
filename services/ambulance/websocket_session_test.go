package ambulance

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"

	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/platform/sessionstate"
	"github.com/bridge-care/backend/internal/platform/token"
	"github.com/bridge-care/backend/internal/platform/token/tokentest"
	"github.com/bridge-care/backend/internal/testutil"
)

func TestWebSocketSessionRevocation(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	service := NewService(nil, env.RedisClient, nil, nil, nil)
	hub := NewHub(service, service.broker, nil)
	hub.checkInterval = 10 * time.Millisecond
	go hub.Run()
	t.Cleanup(hub.Stop)

	signer, verifier := tokentest.New(t)
	handler := NewHandler(service, hub)
	issue := middleware.Authenticate(verifier)(http.HandlerFunc(handler.GenerateWSTicket))
	server := httptest.NewServer(http.HandlerFunc(hub.ServeWS))
	t.Cleanup(server.Close)

	user := uuid.NewString()
	first, second := uuid.NewString(), uuid.NewString()
	ticket := func(sessionID string) string {
		t.Helper()
		access := tokentest.Access(t, signer, token.Claims{UserID: user, Role: "DISPATCHER", SessionID: sessionID})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/ambulance/ws-ticket", nil)
		req.Header.Set("Authorization", "Bearer "+access)
		rec := httptest.NewRecorder()
		issue.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("issue ticket: %d %s", rec.Code, rec.Body.String())
		}
		var result struct {
			Data AmbulanceWSTicketResponse `json:"data"`
		}
		if err := json.NewDecoder(rec.Body).Decode(&result); err != nil {
			t.Fatal(err)
		}
		return result.Data.Ticket
	}
	dial := func(ticket string) (*websocket.Conn, int, error) {
		conn, resp, err := websocket.DefaultDialer.DialContext(t.Context(), "ws"+strings.TrimPrefix(server.URL, "http")+"?ticket="+ticket, nil)
		if conn != nil {
			t.Cleanup(func() { _ = conn.Close() })
		}
		if resp != nil {
			if err != nil {
				_ = resp.Body.Close()
			}
			return conn, resp.StatusCode, err
		}
		return conn, 0, err
	}

	pending := ticket(first)
	firstConn, _, err := dial(ticket(first))
	if err != nil {
		t.Fatal(err)
	}
	secondConn, _, err := dial(ticket(second))
	if err != nil {
		t.Fatal(err)
	}
	if err := sessionstate.New(env.RedisClient).RevokeSession(t.Context(), first, time.Minute); err != nil {
		t.Fatal(err)
	}

	t.Run("rejects pending ticket", func(t *testing.T) {
		if _, code, err := dial(pending); err == nil || code != http.StatusUnauthorized {
			t.Fatalf("revoked session ticket: status=%d, err=%v", code, err)
		}
	})
	t.Run("closes revoked connection", func(t *testing.T) {
		if err := firstConn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
			t.Fatal(err)
		}
		_, _, err := firstConn.ReadMessage()
		var closed *websocket.CloseError
		if !errors.As(err, &closed) || closed.Code != websocket.ClosePolicyViolation {
			t.Fatalf("want WebSocket close code 1008, got %v", err)
		}
	})
	t.Run("keeps another session on radar", func(t *testing.T) {
		service.broadcastTelemetry(t.Context(), &Fleet{ID: uuid.New()}, nil, -6.19, 106.84, time.Now())
		if err := secondConn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
			t.Fatal(err)
		}
		var message outboundWSEvent
		if err := secondConn.ReadJSON(&message); err != nil || message.Event != "LOCATION_UPDATED" {
			t.Fatalf("want telemetry on second session, got %+v, %v", message, err)
		}
	})
	t.Run("stops hub with a connected session", func(t *testing.T) {
		done := make(chan struct{})
		go func() {
			hub.Stop()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("Hub.Stop blocked by an active connection")
		}
	})
	t.Run("rejects ticket if revocation check fails", func(t *testing.T) {
		pending := ticket(second)
		key := "revoked:user:" + user
		if err := env.RedisClient.LPush(t.Context(), key, "unexpected list").Err(); err != nil {
			t.Fatal(err)
		}
		if _, err := service.ValidateAndConsumeWSTicket(t.Context(), pending); !errors.Is(err, ErrInvalidWSTicket) {
			t.Fatalf("want invalid ticket after Redis error, got %v", err)
		}
	})
}
