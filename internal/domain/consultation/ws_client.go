package consultation

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

type outboundFrame struct {
	messageType int
	payload     []byte
	closeAfter  bool
}

type outboundWSEvent struct {
	Event string          `json:"event"`
	Data  json.RawMessage `json:"data"`
}

type Client struct {
	Hub            *Hub
	Conn           *websocket.Conn
	UserID         uuid.UUID
	Role           string
	ConsultationID uuid.UUID
	Send           chan outboundFrame
	sendMu         sync.RWMutex
	closed         bool
	rateMu         sync.Mutex
	chatWinStart   time.Time
	chatWinCount   int
	sigWinStart    time.Time
	sigWinCount    int
}

func (c *Client) allowEvent(event string, limit int, window time.Duration) bool {
	c.rateMu.Lock()
	defer c.rateMu.Unlock()
	now := time.Now()
	if event == "WEBRTC_SIGNAL" {
		if now.Sub(c.sigWinStart) >= window {
			c.sigWinStart = now
			c.sigWinCount = 0
		}
		c.sigWinCount++
		return c.sigWinCount <= limit
	}
	if now.Sub(c.chatWinStart) >= window {
		c.chatWinStart = now
		c.chatWinCount = 0
	}
	c.chatWinCount++
	return c.chatWinCount <= limit
}

func (c *Client) closeSend() {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	if c.closed {
		return
	}
	c.closed = true
	close(c.Send)
}

func (c *Client) enqueue(frame outboundFrame) bool {
	c.sendMu.RLock()
	defer c.sendMu.RUnlock()
	if c.closed {
		return false
	}
	select {
	case c.Send <- frame:
		return true
	default:
		return false
	}
}

func (c *Client) ReadPump(ctx context.Context) {
	defer func() {
		c.Hub.requestUnregister(c)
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
		case frame, ok := <-c.Send:
			_ = c.Conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if !ok {
				_ = c.Conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""))
				return
			}
			if err := c.Conn.WriteMessage(frame.messageType, frame.payload); err != nil {
				return
			}
			if frame.closeAfter {
				_ = c.Conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, "Session ended"))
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
