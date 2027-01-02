package consultation

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/gorilla/websocket"

	"github.com/bridge-care/backend/internal/platform/realtime"
	"github.com/bridge-care/backend/internal/platform/sessionstate"
)

func (h *Hub) watchConnection(ctx context.Context, client *Client) {
	var terminal terminalFrame
	if realtime.WaitUntilEnded(ctx, h.connectionCheck, func(ctx context.Context) (bool, error) {
		var err error
		terminal, err = h.checkConnection(ctx, client)
		return terminal.code != 0, err
	}) {
		client.terminate(terminal)
	}
}

func (h *Hub) checkConnection(ctx context.Context, client *Client) (terminalFrame, error) {
	revoked, revocationErr := sessionstate.New(h.service.redis).IsSessionRevoked(ctx, client.session)
	if revoked {
		return terminalFrame{code: websocket.ClosePolicyViolation, reason: "Sesi login telah dicabut."}, nil
	}
	status, err := h.service.GetConsultationStatus(ctx, client.ConsultationID)
	if errors.Is(err, ErrConsultationNotFound) || (err == nil && !statusAllowsRoom(status)) {
		data := terminationData(client.ConsultationID, "SESSION_ENDED", "Sesi telekonsultasi telah berakhir.")
		return terminalFrame{payload: encodeWSEvent("SESSION_TERMINATED", data), code: websocket.CloseNormalClosure, reason: "Session ended"}, nil
	}
	return terminalFrame{}, errors.Join(revocationErr, err)
}

func (h *Hub) sendMessageFailure(client *Client, code, messageID string) {
	message := "Pesan gagal disimpan. Silakan coba lagi."
	switch code {
	case "SESSION_ENDED":
		message = "Konsultasi telah berakhir."
	case "MESSAGE_REJECTED":
		message = "Pesan tidak dapat diterima. Periksa isi atau lampirannya."
	}
	data := map[string]string{"code": code, "message": message}
	if messageID != "" {
		data["message_id"] = messageID
	}
	if !client.enqueue(outboundFrame{messageType: websocket.TextMessage, payload: encodeWSEvent("MESSAGE_FAILED", data)}) {
		h.requestUnregister(client)
	}
}

func encodeWSEvent(event string, data map[string]string) []byte {
	raw, _ := json.Marshal(data)
	payload, _ := json.Marshal(outboundWSEvent{Event: event, Data: raw})
	return payload
}
