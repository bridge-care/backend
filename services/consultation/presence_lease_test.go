package consultation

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
	"github.com/bridge-care/backend/internal/platform/sessionstate"
	"github.com/bridge-care/backend/internal/testutil"
)

func TestPresenceLeaseExpiresAfterReplicaLoss(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	opts, err := redis.ParseURL(env.RedisURL)
	if err != nil {
		t.Fatal(err)
	}
	first := redis.NewClient(opts)
	t.Cleanup(func() { _ = first.Close() })
	id := uuid.New()
	ctx := t.Context()
	patient := presenceKeys(id, "PATIENT")
	doctor := presenceKeys(id, "DOCTOR")
	if both, err := renewPresence.Run(ctx, first, patient, "lost-replica-client", int64(150)).Int(); err != nil || both != 0 {
		t.Fatalf("register lone patient: paired=%d: %v", both, err)
	}
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		count, err := env.RedisClient.Exists(ctx, patient[0]).Result()
		return count == 0, err
	})
	if both, err := renewPresence.Run(ctx, env.RedisClient, doctor, "doctor", int64(5000)).Int(); err != nil || both != 0 {
		t.Fatalf("lost replica was counted as present: paired=%d: %v", both, err)
	}
	if both, err := renewPresence.Run(ctx, env.RedisClient, patient, "new-patient", int64(5000)).Int(); err != nil || both != 1 {
		t.Fatalf("reconnected patient did not pair: paired=%d: %v", both, err)
	}
}

func TestPresenceDisconnectCancelsBlockedActivation(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	ctx := t.Context()
	id, patient, doctor := seedPresenceSession(t, env)
	repo := NewRepository(env.PGPool)
	hub := NewHub(NewService(repo, env.RedisClient, nil, nil, &config.Config{}), nil, nil)
	server := startPresenceServer(t, hub)
	patientURL := presenceURL(t, hub, server, id, patient, doctor, "PATIENT")
	doctorURL := presenceURL(t, hub, server, id, doctor, doctor, "DOCTOR")
	dialPresence(t, patientURL)
	patientKey := presenceKeys(id, "PATIENT")[0]
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		count, err := env.RedisClient.ZCard(ctx, patientKey).Result()
		return count == 1, err
	})
	tx, err := env.PGPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, `SELECT id FROM consultations WHERE id = $1 FOR UPDATE`, id); err != nil {
		t.Fatal(err)
	}
	conn := dialPresence(t, doctorURL)
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		var blocked bool
		err := env.PGPool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid)))`, tx.Conn().PgConn().PID()).Scan(&blocked)
		return blocked, err
	})
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	doctorKey := presenceKeys(id, "DOCTOR")[0]
	waitPresence(t, "doctor lease remained after disconnect while the row was locked", func(ctx context.Context) (bool, error) {
		count, err := env.RedisClient.ZCard(ctx, doctorKey).Result()
		return count == 0, err
	})
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if status, err := repo.GetConsultationStatus(ctx, id); err != nil || status != "PAID_WAITING_DOCTOR" {
		t.Fatalf("status after releasing the lock = %s: %v", status, err)
	}
}

func seedPresenceSession(t *testing.T, env *testutil.TestEnv) (id, patient, doctor uuid.UUID) {
	t.Helper()
	id, patient, doctor = uuid.New(), uuid.New(), uuid.New()
	if _, err := env.PGPool.Exec(t.Context(), `INSERT INTO consultations (id, consultation_code, patient_id, doctor_id, price, status) VALUES ($1, $2, $3, $4, 10000, 'PAID_WAITING_DOCTOR')`, id, "TC-"+id.String()[:8], patient, doctor); err != nil {
		t.Fatal(err)
	}
	return id, patient, doctor
}

func startPresenceServer(t *testing.T, hub *Hub) *httptest.Server {
	t.Helper()
	go hub.Run()
	t.Cleanup(hub.Stop)
	server := httptest.NewServer(http.HandlerFunc(hub.ServeWS))
	t.Cleanup(server.Close)
	return server
}

func presenceURL(t *testing.T, hub *Hub, server *httptest.Server, id, user, doctor uuid.UUID, role string) string {
	t.Helper()
	ticket, err := hub.service.GenerateWSTicket(t.Context(), authz.Subject{UserID: user, Role: role, ProviderID: &doctor, IsVerified: true}, id, sessionstate.Session{})
	if err != nil {
		t.Fatal(err)
	}
	return "ws" + strings.TrimPrefix(server.URL, "http") + "?ticket=" + ticket.Ticket
}

func dialPresence(t *testing.T, url string) *websocket.Conn {
	t.Helper()
	conn, _, err := websocket.DefaultDialer.DialContext(t.Context(), url, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func waitPresence(t *testing.T, failure string, predicate func(context.Context) (bool, error)) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		ok, err := predicate(ctx)
		if ctx.Err() != nil {
			t.Fatal(failure)
		}
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal(failure)
		case <-ticker.C:
		}
	}
}

func TestPresenceRecoversAcrossHubsWithoutReconnect(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	ctx := t.Context()
	id, patient, doctor := seedPresenceSession(t, env)
	repo := NewRepository(env.PGPool)
	peers := []struct {
		role string
		user uuid.UUID
	}{{"PATIENT", patient}, {"DOCTOR", doctor}}
	start := make(chan struct{})
	results := make(chan error, len(peers))
	var users, addresses []string
	for _, peer := range peers {
		cache := presenceCacheWithWriteFailure(t, env)
		users = append(users, cache.Options().Username)
		hub := NewHub(NewService(repo, cache, nil, nil, &config.Config{}), nil, nil)
		hub.presenceHeartbeat = 40 * time.Millisecond
		hub.presenceTTL = 400 * time.Millisecond
		server := startPresenceServer(t, hub)
		addresses = append(addresses, presenceURL(t, hub, server, id, peer.user, doctor, peer.role))
	}
	for _, url := range addresses {
		go func() {
			<-start
			conn, _, err := websocket.DefaultDialer.DialContext(ctx, url, nil)
			if conn != nil {
				t.Cleanup(func() { _ = conn.Close() })
			}
			results <- err
		}()
	}
	close(start)
	for range peers {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	if t.Failed() {
		return
	}
	waitPresence(t, "Redis did not reject presence renewal from both hubs", func(ctx context.Context) (bool, error) {
		entries, err := env.RedisClient.ACLLog(ctx, 10).Result()
		denied := make(map[string]bool)
		for _, entry := range entries {
			if entry.Object == "zadd" {
				denied[entry.Username] = true
			}
		}
		return denied[users[0]] && denied[users[1]], err
	})
	if status, err := repo.GetConsultationStatus(ctx, id); err != nil || status != "PAID_WAITING_DOCTOR" {
		t.Fatalf("Redis failure changed status to %s: %v", status, err)
	}
	for _, user := range users {
		if err := env.RedisClient.ACLSetUser(ctx, user, "+zadd").Err(); err != nil {
			t.Fatal(err)
		}
	}
	waitPresence(t, "consultation did not activate after Redis recovered", func(ctx context.Context) (bool, error) {
		status, err := repo.GetConsultationStatus(ctx, id)
		return status == "ACTIVE", err
	})
	for _, key := range presenceKeys(id, "PATIENT") {
		assertPresenceLeaseRenewed(t, env.RedisClient, key)
	}
	var activations int
	err := env.PGPool.QueryRow(ctx, `SELECT count(*) FROM outbox WHERE source = 'consultation' AND name = 'audit_recorded' AND payload->>'action' = 'CONSULTATION_ENGAGED' AND payload->>'entity_id' = $1`, id.String()).Scan(&activations)
	if err != nil || activations != 1 {
		t.Fatalf("activation count = %d, want 1: %v", activations, err)
	}
}

func presenceCacheWithWriteFailure(t *testing.T, env *testutil.TestEnv) *redis.Client {
	t.Helper()
	opts, err := redis.ParseURL(env.RedisURL)
	if err != nil {
		t.Fatal(err)
	}
	opts.Username, opts.Password = uuid.NewString(), uuid.NewString()
	if err := env.RedisClient.ACLSetUser(t.Context(), opts.Username, "on", ">"+opts.Password, "~*", "+@all", "-zadd").Err(); err != nil {
		t.Fatal(err)
	}
	cache := redis.NewClient(opts)
	t.Cleanup(func() {
		_ = cache.Close()
		_ = env.RedisClient.ACLDelUser(context.WithoutCancel(t.Context()), opts.Username).Err()
	})
	return cache
}

func assertPresenceLeaseRenewed(t *testing.T, cache *redis.Client, key string) {
	t.Helper()
	members, err := cache.ZRangeWithScores(t.Context(), key, 0, -1).Result()
	if err != nil || len(members) != 1 {
		t.Fatalf("presence %s: want one lease, got %d: %v", key, len(members), err)
	}
	original := members[0]
	waitPresence(t, "original connection did not renew its lease: "+key, func(ctx context.Context) (bool, error) {
		now, err := cache.Time(ctx).Result()
		if err != nil || float64(now.UnixMilli()) <= original.Score {
			return false, err
		}
		members, err := cache.ZRangeWithScores(ctx, key, 0, -1).Result()
		return len(members) == 1 && members[0].Member == original.Member && members[0].Score > float64(now.UnixMilli()), err
	})
}
