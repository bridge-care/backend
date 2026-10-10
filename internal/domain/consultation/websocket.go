package consultation

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 1024,
	CheckOrigin: func(r *http.Request) bool {
		return true
	},
}

type Client struct {
	Hub            *Hub
	Conn           *websocket.Conn
	UserID         uuid.UUID
	ConsultationID uuid.UUID
	Send           chan []byte
}

type Hub struct {
	mu         sync.RWMutex
	rooms      map[uuid.UUID]map[*Client]bool
	register   chan *Client
	unregister chan *Client
	service    Service
}

func NewHub(service Service) *Hub {
	return &Hub{
		rooms:      make(map[uuid.UUID]map[*Client]bool),
		register:   make(chan *Client),
		unregister: make(chan *Client),
		service:    service,
	}
}

func (h *Hub) Run() {
	for {
		select {
		case client := <-h.register:
			h.mu.Lock()
			if _, exists := h.rooms[client.ConsultationID]; !exists {
				h.rooms[client.ConsultationID] = make(map[*Client]bool)
			}
			h.rooms[client.ConsultationID][client] = true
			h.mu.Unlock()

		case client := <-h.unregister:
			h.mu.Lock()
			if clients, exists := h.rooms[client.ConsultationID]; exists {
				if _, ok := clients[client]; ok {
					delete(clients, client)
					close(client.Send)
					if len(clients) == 0 {
						delete(h.rooms, client.ConsultationID)
					}
				}
			}
			h.mu.Unlock()
		}
	}
}

func (h *Hub) BroadcastToRoom(consultationID uuid.UUID, senderID uuid.UUID, message []byte) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	clients, exists := h.rooms[consultationID]
	if !exists {
		return
	}

	for client := range clients {
		if client.UserID != senderID {
			select {
			case client.Send <- message:
			default:
				close(client.Send)
				delete(clients, client)
			}
		}
	}
}

func (c *Client) ReadPump() {
	defer func() {
		c.Hub.unregister <- c
		c.Conn.Close()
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

		var wsMsg WSMessage
		if err := json.Unmarshal(message, &wsMsg); err != nil {
			continue
		}

		if wsMsg.Event == "SEND_MESSAGE" {
			dataMap, ok := wsMsg.Data.(map[string]any)
			if ok {
				content, _ := dataMap["content"].(string)
				msgType, _ := dataMap["message_type"].(string)
				if msgType == "" {
					msgType = "TEXT"
				}

				msg := &Message{
					ID:             uuid.New(),
					ConsultationID: c.ConsultationID,
					SenderID:       c.UserID,
					MessageType:    msgType,
					Content:        content,
					SentAt:         time.Now(),
				}

				_ = c.Hub.service.SaveMessage(context.Background(), msg)
			}
		}

		c.Hub.BroadcastToRoom(c.ConsultationID, c.UserID, message)
	}
}

func (c *Client) WritePump() {
	ticker := time.NewTicker(30 * time.Second)
	defer func() {
		ticker.Stop()
		c.Conn.Close()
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

	userID, consultationID, err := h.service.ValidateAndConsumeWSTicket(r.Context(), ticket)
	if err != nil {
		http.Error(w, "Unauthorized: invalid or expired ticket", http.StatusUnauthorized)
		return
	}

	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("websocket upgrade error: %v", err)
		return
	}

	client := &Client{
		Hub:            h,
		Conn:           conn,
		UserID:         userID,
		ConsultationID: consultationID,
		Send:           make(chan []byte, 256),
	}

	client.Hub.register <- client

	go client.WritePump()
	go client.ReadPump()
}
