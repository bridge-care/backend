package tokentest

import (
	"crypto/rand"
	"encoding/base64"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/token"
)

func NewSigner(t testing.TB) *token.Signer {
	t.Helper()
	var seed [32]byte
	if _, err := rand.Read(seed[:]); err != nil {
		t.Fatal(err)
	}
	signer, err := token.NewSigner(base64.StdEncoding.EncodeToString(seed[:]), false)
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

func New(t testing.TB) (*token.Signer, token.Verifier) {
	t.Helper()
	signer := NewSigner(t)
	return signer, token.NewLocalVerifier(signer.PublicKey())
}

func Access(t testing.TB, signer *token.Signer, claims token.Claims) string {
	t.Helper()
	claims.TokenType = token.Access
	claims.ID = uuid.NewString()
	claims.ExpiresAt = jwt.NewNumericDate(time.Now().Add(time.Hour))
	return Sign(t, signer, claims)
}

func Sign(t testing.TB, signer *token.Signer, claims token.Claims) string {
	t.Helper()
	raw, err := signer.Sign(claims)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
