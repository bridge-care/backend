package sessionstate_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/bridge-care/backend/internal/platform/sessionstate"
	"github.com/bridge-care/backend/internal/platform/token"
	"github.com/golang-jwt/jwt/v5"
)

func TestSessionJSONPreservesClaims(t *testing.T) {
	issuedAt := time.Date(2026, 1, 2, 3, 4, 5, 123456789, time.UTC)
	claims := token.Claims{
		UserID: "user", SessionID: "session",
		RegisteredClaims: jwt.RegisteredClaims{ID: "token", IssuedAt: &jwt.NumericDate{Time: issuedAt}},
	}
	raw, err := json.Marshal(sessionstate.FromClaims(&claims))
	if err != nil {
		t.Fatal(err)
	}
	var session sessionstate.Session
	if err := json.Unmarshal(raw, &session); err != nil {
		t.Fatal(err)
	}
	if session.UserID != claims.UserID || session.SessionID != claims.SessionID || session.TokenID != claims.ID || !session.IssuedAt.Equal(issuedAt) {
		t.Fatalf("session lost claims during JSON round trip: %+v", session)
	}
	claims.SessionID = ""
	claims.IssuedAt = nil
	if legacy := sessionstate.FromClaims(&claims); !legacy.IssuedAt.IsZero() || legacy.SessionID != claims.ID {
		t.Fatalf("legacy session must use token ID without changing issued-at: %+v", legacy)
	}
}
