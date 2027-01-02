package consultation

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"

	"github.com/bridge-care/backend/internal/platform/realtime"
)

func TestConsultationMessageEchoAndRetry(t *testing.T) {
	env, hub, id, claims := newLifecycleRoom(t)
	seedLifecycleSender(t, env, claims.UserID)
	server := startPresenceServer(t, hub)
	sender := dialPresence(t, lifecycleURL(t, hub, server, id, claims))
	peer := dialPresence(t, lifecycleURL(t, hub, server, id, doctorLifecycleClaims(t, env, id)))
	waitRoomClients(t, hub, id, 2)

	messageID := uuid.New()
	data := map[string]any{"message_id": messageID, "content": "Keluhan pusing"}
	writeDeliveryEvent(t, sender, "SEND_MESSAGE", data)
	original := readDeliveryMessage(t, sender, messageID)
	if other := readDeliveryMessage(t, peer, messageID); !other.SentAt.Equal(original.SentAt) {
		t.Fatalf("peer timestamp = %v, want %v", other.SentAt, original.SentAt)
	}

	writeDeliveryEvent(t, sender, "SEND_MESSAGE", data)
	for _, conn := range []*websocket.Conn{sender, peer} {
		if retry := readDeliveryMessage(t, conn, messageID); !retry.SentAt.Equal(original.SentAt) {
			t.Fatalf("retry timestamp = %v, want %v", retry.SentAt, original.SentAt)
		}
	}
	assertDeliveryRow(t, hub, id, messageID, uuid.MustParse(claims.UserID), "Keluhan pusing")

	writeDeliveryEvent(t, sender, "WEBRTC_SIGNAL", map[string]any{"type": "OFFER"})
	var frame outboundWSEvent
	readLifecycleEvent(t, peer, &frame)
	if frame.Event != "WEBRTC_SIGNAL" {
		t.Fatalf("peer event = %q, want WEBRTC_SIGNAL", frame.Event)
	}
	assertLifecycleProbe(t, hub, id, sender, peer)
}

func TestConsultationMessageRetryAfterPublishFailure(t *testing.T) {
	env, hub, id, claims := newLifecycleRoom(t)
	seedLifecycleSender(t, env, claims.UserID)
	hub.broker = &failFirstMessagePublish{Broker: hub.broker}
	server := startPresenceServer(t, hub)
	sender := dialPresence(t, lifecycleURL(t, hub, server, id, claims))
	peer := dialPresence(t, lifecycleURL(t, hub, server, id, doctorLifecycleClaims(t, env, id)))
	waitRoomClients(t, hub, id, 2)

	messageID := uuid.New()
	rawID := strings.ToUpper(messageID.String())
	data := map[string]any{"message_id": rawID, "content": "Pesan"}
	writeDeliveryEvent(t, sender, "SEND_MESSAGE", data)
	assertDeliveryFailure(t, sender, "RETRY_LATER", "Pesan gagal disimpan. Silakan coba lagi.", rawID)
	assertLifecycleProbe(t, hub, id, sender, peer)
	assertDeliveryRow(t, hub, id, messageID, uuid.MustParse(claims.UserID), "Pesan")

	writeDeliveryEvent(t, sender, "SEND_MESSAGE", data)
	readDeliveryMessage(t, sender, messageID)
	readDeliveryMessage(t, peer, messageID)
	assertDeliveryRow(t, hub, id, messageID, uuid.MustParse(claims.UserID), "Pesan")
}

type failFirstMessagePublish struct {
	realtime.Broker
	failed atomic.Bool
}

func (b *failFirstMessagePublish) Publish(ctx context.Context, channel string, senderID uuid.UUID, event string, payload any) error {
	if event == "SEND_MESSAGE" && !b.failed.Swap(true) {
		return errors.New("test publish failure")
	}
	return b.Broker.Publish(ctx, channel, senderID, event, payload)
}

func TestConsultationMessageIDConflicts(t *testing.T) {
	env, hub, id, claims := newLifecycleRoom(t)
	seedLifecycleSender(t, env, claims.UserID)
	doctor := doctorLifecycleClaims(t, env, id)
	if _, err := env.PGPool.Exec(t.Context(), `INSERT INTO consultation_users (id, role, is_active, full_name, email, phone_number) VALUES ($1, 'DOCTOR', TRUE, 'Doctor', 'doctor@example.net', '0812')`, doctor.UserID); err != nil {
		t.Fatal(err)
	}
	otherID := uuid.New()
	if _, err := env.PGPool.Exec(t.Context(), `INSERT INTO consultations (id, consultation_code, patient_id, doctor_id, price, status) SELECT $1, $2, patient_id, doctor_id, price, 'ACTIVE' FROM consultations WHERE id=$3`, otherID, "TC-"+otherID.String()[:8], id); err != nil {
		t.Fatal(err)
	}
	server := startPresenceServer(t, hub)
	sender := dialPresence(t, lifecycleURL(t, hub, server, id, claims))
	peer := dialPresence(t, lifecycleURL(t, hub, server, id, doctor))
	other := dialPresence(t, lifecycleURL(t, hub, server, otherID, claims))
	waitRoomClients(t, hub, id, 2)
	waitRoomClients(t, hub, otherID, 1)

	messageID := uuid.New()
	writeDeliveryEvent(t, sender, "SEND_MESSAGE", map[string]any{"message_id": messageID, "content": "Asli"})
	readDeliveryMessage(t, sender, messageID)
	readDeliveryMessage(t, peer, messageID)
	for _, tc := range []struct {
		name    string
		conn    *websocket.Conn
		content string
	}{
		{"content", sender, "Berbeda"},
		{"sender", peer, "Asli"},
		{"consultation", other, "Asli"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeDeliveryEvent(t, tc.conn, "SEND_MESSAGE", map[string]any{"message_id": messageID, "content": tc.content})
			assertDeliveryFailure(t, tc.conn, "MESSAGE_REJECTED", "Pesan tidak dapat diterima. Periksa isi atau lampirannya.", messageID.String())
		})
	}
	assertDeliveryRow(t, hub, id, messageID, uuid.MustParse(claims.UserID), "Asli")
	assertNoLifecycleMessages(t, hub, otherID)
}

func TestConsultationSaveMessageConcurrentRetry(t *testing.T) {
	env, hub, id, claims := newLifecycleRoom(t)
	seedLifecycleSender(t, env, claims.UserID)
	senderID, messageID := uuid.MustParse(claims.UserID), uuid.New()
	const senders = 4
	type result struct {
		sentAt time.Time
		err    error
	}
	results := make(chan result, senders)
	start := make(chan struct{})
	for i := range senders {
		go func() {
			<-start
			msg := Message{ID: messageID, ConsultationID: id, SenderID: senderID, MessageType: "TEXT", Content: "Asli", SentAt: time.Unix(int64(i+1), 0).UTC()}
			err := hub.service.repo.SaveMessage(t.Context(), &msg)
			results <- result{sentAt: msg.SentAt, err: err}
		}()
	}
	close(start)
	var sentAt time.Time
	for range senders {
		got := <-results
		if got.err != nil {
			t.Errorf("SaveMessage = %v", got.err)
		}
		if sentAt.IsZero() {
			sentAt = got.sentAt
		} else if !got.sentAt.Equal(sentAt) {
			t.Errorf("SaveMessage timestamp = %v, want %v", got.sentAt, sentAt)
		}
	}
	assertDeliveryRow(t, hub, id, messageID, senderID, "Asli")
}

func TestConsultationAttachmentRetry(t *testing.T) {
	env, hub, id, claims := newLifecycleRoom(t)
	seedLifecycleSender(t, env, claims.UserID)
	ctx := t.Context()
	if _, err := env.PGPool.Exec(ctx, `INSERT INTO consultation_providers (id, user_id, is_verified, hourly_rate) SELECT doctor_id, $1, TRUE, 10000 FROM consultations WHERE id=$2`, uuid.New(), id); err != nil {
		t.Fatal(err)
	}
	server := startPresenceServer(t, hub)
	sender := dialPresence(t, lifecycleURL(t, hub, server, id, claims))
	peer := dialPresence(t, lifecycleURL(t, hub, server, id, doctorLifecycleClaims(t, env, id)))
	waitRoomClients(t, hub, id, 2)

	fileID, messageID, otherFileID := uuid.New(), uuid.New(), uuid.New()
	fileURL := "/api/v1/uploads/" + fileID.String()
	data := map[string]any{"message_id": messageID, "file_url": fileURL, "message_type": "DOCUMENT"}
	writeDeliveryEvent(t, sender, "SEND_MESSAGE", data)
	assertDeliveryFailureWithin(t, sender, "RETRY_LATER", "Pesan gagal disimpan. Silakan coba lagi.", messageID.String(), 5*time.Second)
	assertNoLifecycleMessages(t, hub, id)
	assertLifecycleProbe(t, hub, id, sender, peer)

	if _, err := env.PGPool.Exec(ctx, `INSERT INTO consultation_files (id, uploader_id) VALUES ($1, $2), ($3, $4)`, fileID, claims.UserID, otherFileID, uuid.New()); err != nil {
		t.Fatal(err)
	}
	writeDeliveryEvent(t, sender, "SEND_MESSAGE", map[string]any{"message_id": messageID, "file_url": "/api/v1/uploads/" + otherFileID.String(), "message_type": "DOCUMENT"})
	assertDeliveryFailure(t, sender, "MESSAGE_REJECTED", "Pesan tidak dapat diterima. Periksa isi atau lampirannya.", messageID.String())
	assertNoLifecycleMessages(t, hub, id)
	assertLifecycleProbe(t, hub, id, sender, peer)

	for range 2 {
		writeDeliveryEvent(t, sender, "SEND_MESSAGE", data)
		for _, conn := range []*websocket.Conn{sender, peer} {
			msg := readDeliveryMessage(t, conn, messageID)
			if payload, ok := msg.Payload.(map[string]any); !ok || payload["file_url"] != fileURL {
				t.Fatalf("attachment payload = %v", msg.Payload)
			}
		}
	}
	assertDeliveryRow(t, hub, id, messageID, uuid.MustParse(claims.UserID), "")
	var events int
	if err := env.PGPool.QueryRow(ctx, `SELECT count(*) FROM outbox WHERE source='consultation' AND name='attachment_shared' AND aggregate_id=$1`, id.String()).Scan(&events); err != nil || events != 1 {
		t.Fatalf("attachment_shared events = %d, err = %v", events, err)
	}
}

func TestConsultationMessageRejectionAndRateLimit(t *testing.T) {
	_, hub, id, claims := newLifecycleRoom(t)
	sender := dialPresence(t, lifecycleURL(t, hub, startPresenceServer(t, hub), id, claims))
	waitRoomClients(t, hub, id, 1)
	messageID := uuid.NewString()
	const rejected = "Pesan tidak dapat diterima. Periksa isi atau lampirannya."
	cases := []struct {
		data map[string]any
		id   string
	}{
		{map[string]any{"message_id": "invalid", "content": "Pesan"}, ""},
		{map[string]any{"message_id": uuid.Nil, "content": "Pesan"}, ""},
		{map[string]any{"message_id": 123, "content": "Pesan"}, ""},
		{map[string]any{"message_id": messageID, "content": " ", "file_url": " "}, messageID},
		{map[string]any{"message_id": messageID, "content": "Pesan", "message_type": "VIDEO"}, messageID},
		{map[string]any{"message_id": messageID, "file_url": "/berkas-tidak-sah"}, messageID},
		{map[string]any{"message_id": messageID, "content": "Pesan\x00"}, messageID},
		{map[string]any{"message_id": messageID, "content": 123, "file_url": "/api/v1/uploads/" + uuid.NewString()}, messageID},
	}
	for _, tc := range cases {
		writeDeliveryEvent(t, sender, "SEND_MESSAGE", tc.data)
		assertDeliveryFailure(t, sender, "MESSAGE_REJECTED", rejected, tc.id)
	}
	for sent := len(cases); sent < 15; sent++ {
		writeDeliveryEvent(t, sender, "SEND_MESSAGE", map[string]any{"message_id": messageID})
		assertDeliveryFailure(t, sender, "MESSAGE_REJECTED", rejected, messageID)
	}
	writeDeliveryEvent(t, sender, "SEND_MESSAGE", map[string]any{"message_id": messageID, "content": "Pesan"})
	assertDeliveryFailure(t, sender, "RETRY_LATER", "Pesan gagal disimpan. Silakan coba lagi.", messageID)
	assertNoLifecycleMessages(t, hub, id)
}

func writeDeliveryEvent(t *testing.T, conn *websocket.Conn, event string, data map[string]any) {
	t.Helper()
	if err := conn.WriteJSON(map[string]any{"event": event, "data": data}); err != nil {
		t.Fatal(err)
	}
}

func readDeliveryMessage(t *testing.T, conn *websocket.Conn, id uuid.UUID) Message {
	t.Helper()
	var frame outboundWSEvent
	readLifecycleEvent(t, conn, &frame)
	var msg Message
	if err := json.Unmarshal(frame.Data, &msg); err != nil || frame.Event != "SEND_MESSAGE" || msg.ID != id {
		t.Fatalf("delivery event = %s, data = %s, err = %v; want SEND_MESSAGE for %v", frame.Event, frame.Data, err, id)
	}
	return msg
}

func assertDeliveryFailure(t *testing.T, conn *websocket.Conn, code, message, messageID string) {
	t.Helper()
	assertDeliveryFailureWithin(t, conn, code, message, messageID, 2*time.Second)
}

func assertDeliveryFailureWithin(t *testing.T, conn *websocket.Conn, code, message, messageID string, timeout time.Duration) {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		t.Fatal(err)
	}
	var frame outboundWSEvent
	if err := conn.ReadJSON(&frame); err != nil {
		t.Fatal(err)
	}
	var data map[string]string
	err := json.Unmarshal(frame.Data, &data)
	id, hasID := data["message_id"]
	if err != nil || frame.Event != "MESSAGE_FAILED" || data["code"] != code || data["message"] != message || id != messageID || hasID != (messageID != "") {
		t.Fatalf("failure event = %s, data = %s, err = %v; want %s for %q", frame.Event, frame.Data, err, code, messageID)
	}
}

func assertDeliveryRow(t *testing.T, hub *Hub, consultationID, messageID, senderID uuid.UUID, content string) {
	t.Helper()
	rows, err := hub.service.repo.ListMessages(t.Context(), consultationID, 10)
	if err != nil || len(rows) != 1 || rows[0].ID != messageID || rows[0].SenderID != senderID || rows[0].Content != content {
		t.Fatalf("stored messages = %+v, err = %v; want original message %v", rows, err, messageID)
	}
}
