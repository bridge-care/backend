package consultation

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"

	"github.com/bridge-care/backend/internal/platform/logger"
	"github.com/bridge-care/backend/internal/platform/realtime"
)

type hubRegistration struct {
	client *Client
	ctx    context.Context
}

type Hub struct {
	mu             sync.RWMutex
	rooms          map[uuid.UUID]map[*Client]bool
	subscribers    map[uuid.UUID]*redis.PubSub
	register       chan hubRegistration
	unregister     chan *Client
	ctx            context.Context
	cancel         context.CancelFunc
	runOnce        sync.Once
	workers        sync.WaitGroup
	service        *Service
	broker         realtime.Broker
	allowedOrigins []string
	upgrader       websocket.Upgrader
}

func NewHub(service *Service, broker realtime.Broker, allowedOrigins []string) *Hub {
	ctx, cancel := context.WithCancel(context.Background())
	h := &Hub{
		rooms:          make(map[uuid.UUID]map[*Client]bool),
		subscribers:    make(map[uuid.UUID]*redis.PubSub),
		register:       make(chan hubRegistration),
		unregister:     make(chan *Client, 64),
		ctx:            ctx,
		cancel:         cancel,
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
	h.shutdownRooms()
	h.workers.Wait()
}

func (h *Hub) startClient(reg hubRegistration) {
	h.workers.Go(reg.client.WritePump)
	h.workers.Go(func() {
		ctx, cancel := context.WithCancel(reg.ctx)
		defer cancel()
		stop := context.AfterFunc(h.ctx, cancel)
		defer stop()
		reg.client.ReadPump(ctx)
	})
}

func (h *Hub) shutdownRooms() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for cid, pubsub := range h.subscribers {
		_ = pubsub.Close()
		delete(h.subscribers, cid)
	}
	for cid, clients := range h.rooms {
		for client := range clients {
			client.closeSend()
			_ = client.Conn.Close()
		}
		delete(h.rooms, cid)
	}
}

func (h *Hub) handleRegister(client *Client) {
	h.mu.Lock()
	if _, exists := h.rooms[client.ConsultationID]; !exists {
		h.rooms[client.ConsultationID] = make(map[*Client]bool)
		pubsub := h.subscribeRoomSync(client.ConsultationID)
		if pubsub != nil {
			h.subscribers[client.ConsultationID] = pubsub
			h.workers.Go(func() { h.consumeRoomPubSub(client.ConsultationID, pubsub) })
		}
	}
	h.rooms[client.ConsultationID][client] = true

	hasPatient := false
	hasDoctor := false
	for c := range h.rooms[client.ConsultationID] {
		switch c.Role {
		case "DOCTOR":
			hasDoctor = true
		case "PATIENT":
			hasPatient = true
		}
	}
	h.mu.Unlock()

	if hasPatient && hasDoctor {
		h.workers.Go(func() {
			_ = h.service.EngageSession(h.ctx, client.ConsultationID)
		})
	}
}

func (h *Hub) handleUnregister(client *Client) {
	h.mu.Lock()
	if clients, exists := h.rooms[client.ConsultationID]; exists {
		if _, ok := clients[client]; ok {
			delete(clients, client)
			client.closeSend()
			_ = client.Conn.Close()
			if len(clients) == 0 {
				delete(h.rooms, client.ConsultationID)
				if pubsub, hasSub := h.subscribers[client.ConsultationID]; hasSub {
					_ = pubsub.Close()
					delete(h.subscribers, client.ConsultationID)
				}
			}
		}
	}
	h.mu.Unlock()
}

func (h *Hub) subscribeRoomSync(consultationID uuid.UUID) *redis.PubSub {
	if h.broker == nil {
		return nil
	}
	channelName := "consultation:channel:" + consultationID.String()
	pubsub := h.broker.Subscribe(h.ctx, channelName)
	if pubsub == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(h.ctx, 2*time.Second)
	defer cancel()
	_, _ = pubsub.Receive(ctx)
	return pubsub
}

func (h *Hub) consumeRoomPubSub(consultationID uuid.UUID, pubsub *redis.PubSub) {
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
		h.broadcastToRoom(consultationID, envelope.SenderID, envelope.Event == "SESSION_TERMINATED", clientMessage)
	}
}

func (h *Hub) broadcastToRoom(consultationID, senderID uuid.UUID, isTermination bool, clientMessage []byte) {
	h.mu.RLock()
	roomClients := h.rooms[consultationID]
	targets := make([]*Client, 0, len(roomClients))
	for client := range roomClients {
		targets = append(targets, client)
	}
	h.mu.RUnlock()

	for _, client := range targets {
		if isTermination {
			if !client.enqueue(outboundFrame{
				messageType: websocket.TextMessage,
				payload:     clientMessage,
				closeAfter:  true,
			}) {
				h.requestUnregister(client)
			}
			continue
		}
		if senderID == uuid.Nil || client.UserID != senderID {
			if !client.enqueue(outboundFrame{
				messageType: websocket.TextMessage,
				payload:     clientMessage,
			}) {
				h.requestUnregister(client)
			}
		}
	}
}

func (h *Hub) requestUnregister(client *Client) {
	select {
	case h.unregister <- client:
	case <-h.ctx.Done():
	default:
	}
}

func (h *Hub) HandleIncomingMessage(ctx context.Context, client *Client, raw []byte) {
	var wsMsg WSMessage
	if err := json.Unmarshal(raw, &wsMsg); err != nil {
		return
	}
	channelName := "consultation:channel:" + client.ConsultationID.String()

	switch wsMsg.Event {
	case "SEND_MESSAGE":
		if !client.allowEvent("SEND_MESSAGE", 15, 10*time.Second) {
			return
		}
		dataMap, ok := wsMsg.Data.(map[string]any)
		if !ok {
			return
		}
		content, _ := dataMap["content"].(string)
		msgType, _ := dataMap["message_type"].(string)
		fileURL, _ := dataMap["file_url"].(string)
		msgType = strings.ToUpper(strings.TrimSpace(msgType))
		if msgType == "" {
			msgType = "TEXT"
		}
		if msgType != "TEXT" && msgType != "IMAGE" && msgType != "DOCUMENT" {
			return
		}
		fileURL = strings.TrimSpace(fileURL)
		if strings.TrimSpace(content) == "" && fileURL == "" {
			return
		}
		if fileURL != "" && !h.service.ValidateUploadedAttachment(ctx, client.UserID, fileURL) {
			logger.Warn("rejected unauthorized consultation file attachment", "user_id", client.UserID.String())
			return
		}
		var payloadData map[string]any
		if fileURL != "" {
			payloadData = map[string]any{"file_url": fileURL}
		}
		msg := &Message{
			ID:             uuid.New(),
			ConsultationID: client.ConsultationID,
			SenderID:       client.UserID,
			MessageType:    msgType,
			Content:        content,
			Payload:        payloadData,
			SentAt:         time.Now().UTC(),
		}
		if err := h.service.SaveMessage(ctx, msg); err != nil {
			logger.Warn("consultation message persist failed", "consultation_id", client.ConsultationID.String(), "error", err.Error())
			return
		}
		if h.broker != nil {
			_ = h.broker.Publish(ctx, channelName, client.UserID, "SEND_MESSAGE", msg)
		}
	case "WEBRTC_SIGNAL":
		if !client.allowEvent("WEBRTC_SIGNAL", 60, 10*time.Second) {
			return
		}
		status, err := h.service.GetConsultationStatus(ctx, client.ConsultationID)
		if err != nil || status != "ACTIVE" {
			return
		}
		if h.broker != nil {
			_ = h.broker.Publish(ctx, channelName, client.UserID, "WEBRTC_SIGNAL", wsMsg.Data)
		}
	}
}

func (h *Hub) ServeWS(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("token") != "" || r.URL.Query().Get("jwt") != "" {
		http.Error(w, "Forbidden: JWT in query parameter is prohibited", http.StatusForbidden)
		return
	}
	ticket := r.URL.Query().Get("ticket")
	if ticket == "" {
		http.Error(w, "Unauthorized: missing websocket ticket", http.StatusUnauthorized)
		return
	}

	userID, consultationID, role, err := h.service.ValidateAndConsumeWSTicket(r.Context(), ticket)
	if err != nil {
		http.Error(w, "Unauthorized: invalid or expired ticket", http.StatusUnauthorized)
		return
	}

	conn, err := h.upgrader.Upgrade(w, r, nil)
	if err != nil {
		logger.Error("websocket upgrade error", "error", err.Error())
		return
	}

	client := &Client{
		Hub:            h,
		Conn:           conn,
		UserID:         userID,
		Role:           role,
		ConsultationID: consultationID,
		Send:           make(chan outboundFrame, 256),
	}

	select {
	case h.register <- hubRegistration{client: client, ctx: context.WithoutCancel(r.Context())}:
	case <-h.ctx.Done():
		_ = conn.Close()
		return
	}

}
