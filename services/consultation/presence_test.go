package consultation_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"

	"github.com/bridge-care/backend/internal/platform/authz"
	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/realtime"
	"github.com/bridge-care/backend/internal/platform/sessionstate"
	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/services/consultation"
)

func TestConsultationPresenceAcrossHubs(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	ctx := t.Context()
	id, patient, doctor := uuid.New(), uuid.New(), uuid.New()
	_, err := env.PGPool.Exec(ctx, `INSERT INTO consultations (id, consultation_code, patient_id, doctor_id, price, status) VALUES ($1, $2, $3, $4, 10000, 'PAID_WAITING_DOCTOR')`, id, "TC-"+id.String()[:8], patient, doctor)
	if err != nil {
		t.Fatal(err)
	}
	broker := realtime.NewBroker(env.RedisClient)
	service := consultation.NewService(consultation.NewRepository(env.PGPool), env.RedisClient, nil, broker, &config.Config{})
	server := func(cache *redis.Client) *httptest.Server {
		localBroker := realtime.NewBroker(cache)
		localService := consultation.NewService(consultation.NewRepository(env.PGPool), cache, nil, localBroker, &config.Config{})
		hub := consultation.NewHub(localService, localBroker, nil)
		go hub.Run()
		t.Cleanup(hub.Stop)
		srv := httptest.NewServer(http.HandlerFunc(hub.ServeWS))
		t.Cleanup(srv.Close)
		return srv
	}
	opts, err := redis.ParseURL(env.RedisURL)
	if err != nil {
		t.Fatal(err)
	}
	secondCache := redis.NewClient(opts)
	t.Cleanup(func() { _ = secondCache.Close() })
	a, b := server(env.RedisClient), server(secondCache)
	dial := func(srv *httptest.Server, user uuid.UUID, role string) *websocket.Conn {
		t.Helper()
		ticket, err := service.GenerateWSTicket(ctx, authz.Subject{UserID: user, Role: role, ProviderID: &doctor, IsVerified: true}, id, sessionstate.Session{})
		if err != nil {
			t.Fatal(err)
		}
		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"?ticket="+ticket.Ticket, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}
	first := dial(a, patient, "PATIENT")
	dial(a, patient, "PATIENT")
	waitCount := func(want int64) {
		t.Helper()
		key := "consultation:presence:{" + id.String() + "}:patient"
		testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
			count, err := env.RedisClient.ZCard(ctx, key).Result()
			return count == want, err
		})
	}
	waitCount(2)
	_ = first.Close()
	waitCount(1)
	conn := dial(b, doctor, "DOCTOR")
	_ = conn.SetReadDeadline(time.Now().Add(4 * time.Second))
	var message struct{ Event string }
	if err := conn.ReadJSON(&message); err != nil || message.Event != "SESSION_ENGAGED" {
		t.Fatalf("activation across hubs: %s, %v", message.Event, err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	if err := conn.ReadJSON(&message); err == nil {
		t.Fatalf("unexpected extra message: %s", message.Event)
	}
}
