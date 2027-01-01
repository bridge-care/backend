package ambulance

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/bridge-care/backend/internal/platform/realtime"
	"github.com/bridge-care/backend/internal/testutil"
)

func TestHubStopWaitsForRunAndCanRepeat(t *testing.T) {
	hub := NewHub(nil, nil, nil)
	hub.mu.Lock()
	go hub.Run()
	done := make(chan struct{})
	go func() {
		hub.Stop()
		close(done)
	}()
	select {
	case <-done:
		hub.mu.Unlock()
		t.Fatal("Stop returned before hub cleanup could finish")
	case <-time.After(25 * time.Millisecond):
		hub.mu.Unlock()
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Stop did not finish")
	}
	repeated := make(chan struct{})
	go func() {
		hub.Stop()
		close(repeated)
	}()
	select {
	case <-repeated:
	case <-time.After(time.Second):
		t.Fatal("repeated Stop did not finish")
	}
}

func TestHubUnregisterBurstReleasesRedisSubscription(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	hub := NewHub(nil, realtime.NewBroker(env.RedisClient), nil)
	t.Cleanup(hub.Stop)
	scope := "request:unregister-burst"
	upgrader := websocket.Upgrader{}
	connections := make(chan *websocket.Conn)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err == nil {
			connections <- conn
		}
	}))
	t.Cleanup(server.Close)

	clients := make([]*Client, cap(hub.unregister)+1)
	for i := range clients {
		peer, _, err := websocket.DefaultDialer.DialContext(t.Context(), "ws"+strings.TrimPrefix(server.URL, "http"), nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = peer.Close() })
		clients[i] = &Client{Scope: scope, Conn: <-connections, Send: make(chan outboundFrame)}
		hub.handleRegister(clients[i])
	}

	var releases sync.WaitGroup
	for _, client := range clients {
		releases.Go(func() { hub.requestUnregister(client) })
	}
	released := make(chan struct{})
	go func() {
		releases.Wait()
		close(released)
	}()
	select {
	case <-released:
	case <-time.After(100 * time.Millisecond):
	}
	go hub.Run()

	channel := scopeToRedisChannel(scope)
	deadline := time.Now().Add(time.Second)
	for {
		hub.mu.RLock()
		remaining := len(hub.scopes[scope])
		hub.mu.RUnlock()
		counts, err := env.RedisClient.PubSubNumSub(t.Context(), channel).Result()
		if err != nil {
			t.Fatal(err)
		}
		if remaining == 0 && counts[channel] == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("after %d releases: clients=%d Redis subscriptions=%d", len(clients), remaining, counts[channel])
		}
		time.Sleep(10 * time.Millisecond)
	}
}
