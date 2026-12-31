package events

import (
	"encoding/json"
	"testing"
)

func mustEnvelope(t *testing.T, event Event) []byte {
	t.Helper()
	data, err := json.Marshal(event)
	if err != nil {
		t.Fatalf("marshal envelope error: %v", err)
	}
	return data
}
