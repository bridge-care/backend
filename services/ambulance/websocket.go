package ambulance

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"

	"github.com/bridge-care/backend/internal/platform/logger"
	"github.com/bridge-care/backend/internal/platform/realtime"
	"github.com/bridge-care/backend/internal/platform/sessionstate"
)

type hubRegistration struct {
	client *Client
	ctx    context.Context
}

type Hub struct {
	mu             sync.RWMutex
	scopes         map[string]map[*Client]bool
	subscribers    map[string]*redis.PubSub
	register       chan hubRegistration
	unregister     chan *Client
	ctx            context.Context
	cancel         context.CancelFunc
	runOnce        sync.Once
	workers        sync.WaitGroup
	checkInterval  time.Duration
	service        *Service
	broker         realtime.Broker
	allowedOrigins []string
	upgrader       websocket.Upgrader
}

func NewHub(service *Service, broker realtime.Broker, allowedOrigins []string) *Hub {
	ctx, cancel := context.WithCancel(context.Background())
	h := &Hub{
		scopes:         make(map[string]map[*Client]bool),
		subscribers:    make(map[string]*redis.PubSub),
		register:       make(chan hubRegistration),
		unregister:     make(chan *Client, 64),
		ctx:            ctx,
		cancel:         cancel,
		checkInterval:  realtime.ConnectionCheckInterval,
		service:        service,
		broker:         broker,
		allowedOrigins: allowedOrigins,
	}
	h.upgrader = websocket.Upgrader{
		ReadBufferSize:  4096,
		WriteBufferSize: 4096,
		CheckOrigin: func(r *http.Request) bool {
			return isAllowedWSOrigin(r.Header.Get("Origin"), h.allowedOrigins)
		},
	}
	return h
}

func isAllowedWSOrigin(origin string, allowed []string) bool {
	trimmed := strings.TrimSpace(origin)
	if trimmed == "" {
		return true
	}
	for _, candidate := range allowed {
		if strings.EqualFold(trimmed, strings.TrimSpace(candidate)) {
			return true
		}
	}
	return false
}

func (h *Hub) Stop() {
	h.cancel()
	h.Run()
}

func (h *Hub) Run() {
	h.runOnce.Do(h.run)
}

func (h *Hub) run() {
	for h.ctx.Err() == nil {
		select {
		case <-h.ctx.Done():
		case reg := <-h.register:
			h.handleRegister(reg.client)
			h.startClient(reg)
		case client := <-h.unregister:
			h.handleUnregister(client)
		}
	}
	h.shutdownScopes()
	h.workers.Wait()
}

func (h *Hub) startClient(reg hubRegistration) {
	ctx, cancel := context.WithCancel(reg.ctx)
	stop := context.AfterFunc(h.ctx, cancel)
	h.workers.Go(reg.client.WritePump)
	h.workers.Go(func() {
		defer h.requestUnregister(reg.client)
		defer func() { _ = reg.client.Conn.Close() }()
		defer stop()
		defer cancel()
		reg.client.ReadPump()
	})
	h.workers.Go(func() { h.watchSession(ctx, reg.client) })
}

func (h *Hub) watchSession(ctx context.Context, client *Client) {
	checker := sessionstate.New(h.service.redis)
	if realtime.WaitUntilEnded(ctx, h.checkInterval, func(ctx context.Context) (bool, error) {
		return checker.IsSessionRevoked(ctx, client.Session)
	}) {
		_ = client.Conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.ClosePolicyViolation, ""), time.Now().Add(time.Second))
		_ = client.Conn.Close()
	}
}

func (h *Hub) shutdownScopes() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for scope, pubsub := range h.subscribers {
		_ = pubsub.Close()
		delete(h.subscribers, scope)
	}
	for scope, clients := range h.scopes {
		for client := range clients {
			client.closeSend()
			_ = client.Conn.Close()
		}
		delete(h.scopes, scope)
	}
}

func (h *Hub) handleRegister(client *Client) {
	h.mu.Lock()
	if _, exists := h.scopes[client.Scope]; !exists {
		h.scopes[client.Scope] = make(map[*Client]bool)
		pubsub := h.subscribeScopeSync(client.Scope)
		if pubsub != nil {
			h.subscribers[client.Scope] = pubsub
			h.workers.Go(func() { h.consumeScopePubSub(client.Scope, pubsub) })
		}
	}
	h.scopes[client.Scope][client] = true
	h.mu.Unlock()
}

func (h *Hub) handleUnregister(client *Client) {
	h.mu.Lock()
	if clients, exists := h.scopes[client.Scope]; exists {
		if _, ok := clients[client]; ok {
			delete(clients, client)
			client.closeSend()
			_ = client.Conn.Close()
			if len(clients) == 0 {
				delete(h.scopes, client.Scope)
				if pubsub, hasSub := h.subscribers[client.Scope]; hasSub {
					_ = pubsub.Close()
					delete(h.subscribers, client.Scope)
				}
			}
		}
	}
	h.mu.Unlock()
}

func (h *Hub) subscribeScopeSync(scope string) *redis.PubSub {
	if h.broker == nil {
		return nil
	}
	channelName := scopeToRedisChannel(scope)
	if channelName == "" {
		return nil
	}
	pubsub := h.broker.Subscribe(h.ctx, channelName)
	if pubsub == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(h.ctx, 2*time.Second)
	defer cancel()
	_, _ = pubsub.Receive(ctx)
	return pubsub
}

func scopeToRedisChannel(scope string) string {
	if scope == "radar" {
		return "ambulance:channel:radar"
	}
	if strings.HasPrefix(scope, "request:") {
		return "ambulance:channel:request:" + strings.TrimPrefix(scope, "request:")
	}
	return ""
}

func (h *Hub) consumeScopePubSub(scope string, pubsub *redis.PubSub) {
	ch := pubsub.Channel()
	for msg := range ch {
		var envelope realtime.EventEnvelope
		if err := json.Unmarshal([]byte(msg.Payload), &envelope); err != nil {
			continue
		}
		dataBytes := envelope.Payload
		if len(dataBytes) == 0 {
			dataBytes = json.RawMessage("{}")
		}
		clientMessage, err := json.Marshal(outboundWSEvent{
			Event: envelope.Event,
			Data:  dataBytes,
		})
		if err != nil {
			continue
		}
		h.broadcastToScope(scope, clientMessage)
	}
}

func (h *Hub) broadcastToScope(scope string, clientMessage []byte) {
	h.mu.RLock()
	scopeClients := h.scopes[scope]
	targets := make([]*Client, 0, len(scopeClients))
	for c := range scopeClients {
		targets = append(targets, c)
	}
	h.mu.RUnlock()

	for _, client := range targets {
		if !client.enqueue(outboundFrame{
			messageType: websocket.TextMessage,
			payload:     clientMessage,
		}) {
			h.handleUnregister(client)
		}
	}
}

func (h *Hub) requestUnregister(client *Client) {
	select {
	case h.unregister <- client:
	case <-h.ctx.Done():
	}
}

func (h *Hub) ServeWS(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("token") != "" || r.URL.Query().Get("jwt") != "" {
		http.Error(w, "Forbidden: JWT in query parameter is prohibited", http.StatusForbidden)
		return
	}
	token := r.URL.Query().Get("ticket")
	if token == "" {
		http.Error(w, "Unauthorized: missing websocket ticket", http.StatusUnauthorized)
		return
	}

	ticket, err := h.service.ValidateAndConsumeWSTicket(r.Context(), token)
	if err != nil {
		http.Error(w, "Unauthorized: invalid or expired ticket", http.StatusUnauthorized)
		return
	}

	conn, err := h.upgrader.Upgrade(w, r, nil)
	if err != nil {
		logger.Error("ambulance websocket upgrade error", "error", err.Error())
		return
	}

	client := &Client{
		Conn:    conn,
		Session: ticket.Session,
		Scope:   ticket.Scope,
		Send:    make(chan outboundFrame, 256),
	}

	select {
	case h.register <- hubRegistration{client: client, ctx: context.WithoutCancel(r.Context())}:
	case <-h.ctx.Done():
		_ = conn.Close()
		return
	}

}
