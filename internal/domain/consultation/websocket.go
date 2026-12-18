package consultation

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"

	"github.com/bridge-care/backend/internal/platform/logger"
	"github.com/bridge-care/backend/internal/platform/realtime"
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
	CheckOrigin: func(r *http.Request) bool {
		return true
	},
}

type Client struct {
	Hub            *Hub
	Conn           *websocket.Conn
	UserID         uuid.UUID
	Role           string
	ConsultationID uuid.UUID
	Send           chan []byte
}

type Hub struct {
	mu          sync.RWMutex
	rooms       map[uuid.UUID]map[*Client]bool
	subscribers map[uuid.UUID]*redis.PubSub
	register    chan *Client
	unregister  chan *Client
	service     Service
	broker      realtime.Broker
}

func NewHub(service Service, broker realtime.Broker) *Hub {
	return &Hub{
		rooms:       make(map[uuid.UUID]map[*Client]bool),
		subscribers: make(map[uuid.UUID]*redis.PubSub),
		register:    make(chan *Client),
		unregister:  make(chan *Client),
		service:     service,
		broker:      broker,
	}
}

func (h *Hub) Run() {
	for {
		select {
		case client := <-h.register:
			h.mu.Lock()
			if _, exists := h.rooms[client.ConsultationID]; !exists {
				h.rooms[client.ConsultationID] = make(map[*Client]bool)
				go h.subscribeToRoom(client.ConsultationID)
			}
			h.rooms[client.ConsultationID][client] = true

			hasPatient := false
			hasDoctor := false
			for c := range h.rooms[client.ConsultationID] {
				if c.Role == "DOCTOR" {
					hasDoctor = true
				} else {
					hasPatient = true
				}
			}
			h.mu.Unlock()

			if hasPatient && hasDoctor {
				go func(cid uuid.UUID) {
					_ = h.service.EngageSession(context.Background(), cid)
				}(client.ConsultationID)
			}

		case client := <-h.unregister:
			h.mu.Lock()
			if clients, exists := h.rooms[client.ConsultationID]; exists {
				if _, ok := clients[client]; ok {
					delete(clients, client)
					close(client.Send)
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
	}
}

func (h *Hub) subscribeToRoom(consultationID uuid.UUID) {
	ctx := context.Background()
	channelName := "consultation:channel:" + consultationID.String()
	pubsub := h.broker.Subscribe(ctx, channelName)

	h.mu.Lock()
	h.subscribers[consultationID] = pubsub
	h.mu.Unlock()

	ch := pubsub.Channel()
	for msg := range ch {
		var envelope realtime.EventEnvelope
		if err := json.Unmarshal([]byte(msg.Payload), &envelope); err != nil {
			continue
		}

		h.mu.RLock()
		clients, exists := h.rooms[consultationID]
		if !exists {
			h.mu.RUnlock()
			continue
		}

		clientMessage, _ := json.Marshal(map[string]any{
			"event": envelope.Event,
			"data":  envelope.Payload,
		})

		for client := range clients {
			if envelope.Event == "SESSION_TERMINATED" {
				select {
				case client.Send <- clientMessage:
				default:
				}
				_ = client.Conn.WriteMessage(
					websocket.CloseMessage,
					websocket.FormatCloseMessage(websocket.CloseNormalClosure, "Session ended"),
				)
				continue
			}

			if envelope.SenderID == uuid.Nil || client.UserID != envelope.SenderID {
				select {
				case client.Send <- clientMessage:
				default:
					close(client.Send)
					delete(clients, client)
				}
			}
		}
		h.mu.RUnlock()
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
		dataMap, ok := wsMsg.Data.(map[string]any)
		if ok {
			content, _ := dataMap["content"].(string)
			msgType, _ := dataMap["message_type"].(string)
			fileURL, _ := dataMap["file_url"].(string)
			if msgType == "" {
				msgType = "TEXT"
			}

			var payloadData map[string]any
			if fileURL != "" {
				payloadData = map[string]any{
					"file_url": fileURL,
				}
			}

			msg := &Message{
				ID:             uuid.New(),
				ConsultationID: client.ConsultationID,
				SenderID:       client.UserID,
				MessageType:    msgType,
				Content:        content,
				Payload:        payloadData,
				SentAt:         time.Now(),
			}

			_ = h.service.SaveMessage(ctx, msg)
			_ = h.broker.Publish(ctx, channelName, client.UserID, "SEND_MESSAGE", msg)
		}

	case "WEBRTC_SIGNAL":
		_ = h.broker.Publish(ctx, channelName, client.UserID, "WEBRTC_SIGNAL", wsMsg.Data)
	}
}

func (c *Client) ReadPump(ctx context.Context) {
	defer func() {
		c.Hub.unregister <- c
		_ = c.Conn.Close()
	}()

	c.Conn.SetReadLimit(512 * 1024)
	_ = c.Conn.SetReadDeadline(time.Now().Add(60 * time.Second))
	c.Conn.SetPongHandler(func(string) error {
		_ = c.Conn.SetReadDeadline(time.Now().Add(60 * time.Second))
		return nil
	})

	for {
		_, message, err := c.Conn.ReadMessage()
		if err != nil {
			break
		}
		c.Hub.HandleIncomingMessage(ctx, c, message)
	}
}

func (c *Client) WritePump() {
	ticker := time.NewTicker(30 * time.Second)
	defer func() {
		ticker.Stop()
		_ = c.Conn.Close()
	}()

	for {
		select {
		case message, ok := <-c.Send:
			_ = c.Conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if !ok {
				_ = c.Conn.WriteMessage(websocket.CloseMessage, []byte{})
				return
			}

			w, err := c.Conn.NextWriter(websocket.TextMessage)
			if err != nil {
				return
			}
			_, _ = w.Write(message)

			if err := w.Close(); err != nil {
				return
			}

		case <-ticker.C:
			_ = c.Conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := c.Conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}

func (h *Hub) ServeWS(w http.ResponseWriter, r *http.Request) {
	ticket := r.URL.Query().Get("ticket")
	if ticket == "" {
		http.Error(w, "Unauthorized: missing websocket ticket", http.StatusUnauthorized)
		return
	}

	if r.URL.Query().Get("token") != "" || r.URL.Query().Get("jwt") != "" {
		http.Error(w, "Forbidden: JWT in query parameter is prohibited", http.StatusForbidden)
		return
	}

	userID, consultationID, role, err := h.service.ValidateAndConsumeWSTicketWithRole(r.Context(), ticket)
	if err != nil {
		http.Error(w, "Unauthorized: invalid or expired ticket", http.StatusUnauthorized)
		return
	}

	conn, err := upgrader.Upgrade(w, r, nil)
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
		Send:           make(chan []byte, 256),
	}

	client.Hub.register <- client

	go client.WritePump()
	go client.ReadPump(context.WithoutCancel(r.Context()))
}
