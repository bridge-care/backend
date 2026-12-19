package consultation

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/config"
)

func buildICEServers(cfg *config.Config, userID uuid.UUID, maxTTLSeconds int) []ICEServerConfig {
	servers := []ICEServerConfig{
		{
			URLs: []string{
				"stun:stun.l.google.com:19302",
				"stun:stun1.l.google.com:19302",
			},
		},
	}
	if cfg != nil && len(cfg.TURNURLs) > 0 && cfg.TURNSecret != "" {
		ttl := cfg.TURNTTLSeconds
		if ttl <= 0 {
			ttl = 3600
		}
		if maxTTLSeconds > 0 && maxTTLSeconds < ttl {
			ttl = maxTTLSeconds
		}
		expiry := time.Now().UTC().Unix() + int64(ttl)
		username := fmt.Sprintf("%d:%s", expiry, userID.String())
		mac := hmac.New(sha1.New, []byte(cfg.TURNSecret))
		_, _ = mac.Write([]byte(username))
		credential := base64.StdEncoding.EncodeToString(mac.Sum(nil))
		servers = append(servers, ICEServerConfig{
			URLs:       cfg.TURNURLs,
			Username:   username,
			Credential: credential,
		})
	}
	return servers
}
