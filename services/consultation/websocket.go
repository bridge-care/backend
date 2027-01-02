package consultation

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/redis/go-redis/v9"

	"github.com/bridge-care/backend/internal/platform/logger"
	"github.com/bridge-care/backend/internal/platform/realtime"
)

type hubRegistration struct {
	client *Client
	ctx    context.Context
}

type Hub struct {
	mu                sync.RWMutex
	rooms             map[uuid.UUID]map[*Client]bool
	subscribers       map[uuid.UUID]*redis.PubSub
	register          chan hubRegistration
	unregister        chan *Client
	ctx               context.Context
	cancel            context.CancelFunc
	runOnce           sync.Once
	workers           sync.WaitGroup
	presenceHeartbeat time.Duration
	presenceTTL       time.Duration
	connectionCheck   time.Duration
	service           *Service
	broker            realtime.Broker
	allowedOrigins    []string
	upgrader          websocket.Upgrader
}

func NewHub(service *Service, broker realtime.Broker, allowedOrigins []string) *Hub {
	ctx, cancel := context.WithCancel(context.Background())
	h := &Hub{
		rooms:             make(map[uuid.UUID]map[*Client]bool),
		subscribers:       make(map[uuid.UUID]*redis.PubSub),
		register:          make(chan hubRegistration),
		unregister:        make(chan *Client, 64),
		ctx:               ctx,
		cancel:            cancel,
		presenceHeartbeat: presenceHeartbeat,
		presenceTTL:       presenceTTL,
		connectionCheck:   realtime.ConnectionCheckInterval,
		service:           service,
		broker:            broker,
		allowedOrigins:    allowedOrigins,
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
	ctx, cancel := context.WithCancel(reg.ctx)
	stop := context.AfterFunc(h.ctx, cancel)
	h.workers.Go(func() {
		defer cancel()
		reg.client.WritePump()
	})
	h.workers.Go(func() {
		defer stop()
		reg.client.ReadPump(ctx)
		cancel()
		h.requestUnregister(reg.client)
	})
	h.workers.Go(func() { h.trackPresence(ctx, reg.client) })
	h.workers.Go(func() { h.watchConnection(ctx, reg.client) })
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

	h.mu.Unlock()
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
		h.broadcastToRoom(consultationID, envelope.SenderID, envelope.Event, clientMessage)
	}
}

func (h *Hub) broadcastToRoom(consultationID, senderID uuid.UUID, event string, clientMessage []byte) {
	h.mu.RLock()
	roomClients := h.rooms[consultationID]
	targets := make([]*Client, 0, len(roomClients))
	for client := range roomClients {
		targets = append(targets, client)
	}
	h.mu.RUnlock()

	for _, client := range targets {
		if event == "SESSION_TERMINATED" {
			client.terminate(terminalFrame{
				payload: clientMessage,
				code:    websocket.CloseNormalClosure,
				reason:  "Session ended",
			})
			continue
		}
		if event == "WEBRTC_SIGNAL" && senderID != uuid.Nil && client.UserID == senderID {
			continue
		}
		if !client.enqueue(outboundFrame{
			messageType: websocket.TextMessage,
			payload:     clientMessage,
		}) {
			h.requestUnregister(client)
		}
	}
}

func (h *Hub) requestUnregister(client *Client) {
	select {
	case h.unregister <- client:
	case <-h.ctx.Done():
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
		h.handleSendMessage(ctx, client, channelName, wsMsg.Data)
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

func (h *Hub) handleSendMessage(ctx context.Context, client *Client, channelName string, data any) {
	allowed := client.allowEvent("SEND_MESSAGE", 15, 10*time.Second)
	fields, _ := data.(map[string]any)
	id, rawID, validID := parseClientMessageID(fields)
	if !validID {
		h.sendMessageFailure(client, "MESSAGE_REJECTED", "")
		return
	}
	if !allowed {
		h.sendMessageFailure(client, "RETRY_LATER", rawID)
		return
	}
	msg, err := h.newChatMessage(ctx, client, id, fields)
	if err != nil {
		code := "RETRY_LATER"
		if errors.Is(err, ErrValidation) || errors.Is(err, ErrAttachmentRejected) {
			code = "MESSAGE_REJECTED"
		}
		if !errors.Is(err, ErrValidation) {
			logger.Warn("consultation attachment verification failed", "consultation_id", client.ConsultationID.String(), "code", code)
		}
		h.sendMessageFailure(client, code, rawID)
		return
	}
	if err := h.service.SaveMessage(ctx, msg); err != nil {
		h.rejectUnstoredMessage(client, rawID, err)
		return
	}
	if h.broker != nil {
		if err := h.broker.Publish(ctx, channelName, client.UserID, "SEND_MESSAGE", msg); err == nil {
			return
		}
	}
	logger.Warn("consultation message publish failed", "consultation_id", client.ConsultationID.String(), "message_id", msg.ID.String())
	h.sendMessageFailure(client, "RETRY_LATER", rawID)
}

func parseClientMessageID(fields map[string]any) (uuid.UUID, string, bool) {
	value, exists := fields["message_id"]
	rawID, ok := value.(string)
	if !exists || (ok && rawID == "") {
		return uuid.Nil, "", true
	}
	if !ok || uuid.Validate(rawID) != nil {
		return uuid.Nil, "", false
	}
	id, err := uuid.Parse(rawID)
	return id, rawID, err == nil && id != uuid.Nil
}

func (h *Hub) newChatMessage(ctx context.Context, client *Client, id uuid.UUID, fields map[string]any) (*Message, error) {
	content, validContent := fields["content"].(string)
	messageType, validType := fields["message_type"].(string)
	fileURL, validFile := fields["file_url"].(string)
	if (!validContent && fields["content"] != nil) || (!validType && fields["message_type"] != nil) || (!validFile && fields["file_url"] != nil) {
		return nil, ErrValidation
	}
	if strings.ContainsRune(content, 0) {
		return nil, ErrValidation
	}
	messageType = strings.ToUpper(strings.TrimSpace(messageType))
	if messageType == "" {
		messageType = "TEXT"
	}
	if messageType != "TEXT" && messageType != "IMAGE" && messageType != "DOCUMENT" {
		return nil, ErrValidation
	}
	fileURL = strings.TrimSpace(fileURL)
	if strings.TrimSpace(content) == "" && fileURL == "" {
		return nil, ErrValidation
	}
	if id == uuid.Nil {
		id = uuid.New()
	}
	var payload map[string]any
	if fileURL != "" {
		if err := h.service.ValidateUploadedAttachment(ctx, client.UserID, fileURL); err != nil {
			return nil, err
		}
		payload = map[string]any{"file_url": fileURL}
	}
	return &Message{
		ID:             id,
		ConsultationID: client.ConsultationID,
		SenderID:       client.UserID,
		MessageType:    messageType,
		Content:        content,
		Payload:        payload,
		SentAt:         time.Now().UTC().Truncate(time.Microsecond),
	}, nil
}

func (h *Hub) rejectUnstoredMessage(client *Client, messageID string, err error) {
	code, logCode := "RETRY_LATER", "persist_failed"
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, ErrInvalidSessionState):
		code, logCode = "SESSION_ENDED", "session_ended"
	case errors.Is(err, ErrMessageConflict):
		code, logCode = "MESSAGE_REJECTED", "message_conflict"
	case errors.As(err, &pgErr):
		logCode = pgErr.Code
	}
	logger.Warn("consultation message persist failed", "consultation_id", client.ConsultationID.String(), "code", logCode)
	h.sendMessageFailure(client, code, messageID)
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

	authorized, err := h.service.ValidateAndConsumeWSTicket(r.Context(), ticket)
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
		UserID:         authorized.UserID,
		Role:           authorized.Role,
		ConsultationID: authorized.ConsultationID,
		session:        authorized.Session,
		Send:           make(chan outboundFrame, 256),
		terminal:       make(chan terminalFrame, 1),
	}

	select {
	case h.register <- hubRegistration{client: client, ctx: context.WithoutCancel(r.Context())}:
	case <-h.ctx.Done():
		_ = conn.Close()
		return
	}

}
