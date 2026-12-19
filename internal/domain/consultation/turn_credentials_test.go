package consultation

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/config"
)

func TestBuildICEServersHMACAndTTLClamp(t *testing.T) {
	userID := uuid.New()
	stunOnly := buildICEServers(&config.Config{}, userID, 1800)
	if len(stunOnly) != 1 || stunOnly[0].Username != "" {
		t.Fatalf("expected STUN-only servers, got %+v", stunOnly)
	}

	secret := "coturn-shared-secret"
	servers := buildICEServers(&config.Config{
		TURNURLs:       []string{"turn:turn.bridgecare.local:3478?transport=udp"},
		TURNSecret:     secret,
		TURNTTLSeconds: 3600,
	}, userID, 300)
	if len(servers) != 2 {
		t.Fatalf("expected STUN + TURN servers, got %d", len(servers))
	}
	turn := servers[1]
	if !strings.HasSuffix(turn.Username, ":"+userID.String()) {
		t.Fatalf("unexpected TURN username format: %s", turn.Username)
	}
	mac := hmac.New(sha1.New, []byte(secret))
	_, _ = mac.Write([]byte(turn.Username))
	expectedCred := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	if turn.Credential != expectedCred {
		t.Fatalf("TURN HMAC-SHA1 credential mismatch: expected %s got %s", expectedCred, turn.Credential)
	}
}
