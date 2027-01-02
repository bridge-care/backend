package token

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/golang-jwt/jwt/v5"
)

const (
	Issuer  = "bridgecare-identity"
	Access  = "access"
	Refresh = "refresh"
)

var (
	ErrTokenType  = errors.New("unexpected token type")
	ErrMissingID  = errors.New("missing token identifier")
	errUnknownKey = errors.New("unknown token key")
)

type Claims struct {
	UserID     string  `json:"user_id"`
	ProviderID *string `json:"provider_id,omitempty"`
	Email      string  `json:"email"`
	Role       string  `json:"role"`
	IsVerified bool    `json:"is_verified"`
	TokenType  string  `json:"token_type,omitempty"`
	SessionID  string  `json:"sid,omitempty"`
	jwt.RegisteredClaims
}

type Signer struct {
	private ed25519.PrivateKey
	public  ed25519.PublicKey
	kid     string
}

func NewSigner(encodedSeed string, allowTemporary bool) (*Signer, error) {
	var private ed25519.PrivateKey
	if encodedSeed == "" {
		if !allowTemporary {
			return nil, errors.New("JWT_SIGNING_KEY must be configured")
		}
		_, key, err := ed25519.GenerateKey(nil)
		if err != nil {
			return nil, fmt.Errorf("generate temporary JWT signing key: %w", err)
		}
		private = key
		slog.Warn("JWT_SIGNING_KEY is empty; using a temporary signing key")
	} else {
		seed, err := base64.StdEncoding.Strict().DecodeString(encodedSeed)
		if err != nil || len(seed) != ed25519.SeedSize || base64.StdEncoding.EncodeToString(seed) != encodedSeed {
			return nil, errors.New("JWT_SIGNING_KEY must be a standard base64-encoded 32-byte seed")
		}
		private = ed25519.NewKeyFromSeed(seed)
	}
	public, ok := private.Public().(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("JWT signing key has no Ed25519 public key")
	}
	return &Signer{private: private, public: public, kid: keyID(public)}, nil
}

func (s *Signer) PublicKey() ed25519.PublicKey {
	return append(ed25519.PublicKey(nil), s.public...)
}

func (s *Signer) Sign(claims Claims) (string, error) {
	claims.Issuer = Issuer
	tok := jwt.NewWithClaims(jwt.SigningMethodEdDSA, &claims)
	tok.Header["kid"] = s.kid
	return tok.SignedString(s.private)
}

func keyID(public ed25519.PublicKey) string {
	digest := sha256.Sum256(public)
	return base64.RawURLEncoding.EncodeToString(digest[:16])
}

type Verifier interface {
	Verify(ctx context.Context, raw, expectedType string) (*Claims, error)
}

type lookupVerifier func(context.Context, string) (ed25519.PublicKey, error)

func NewLocalVerifier(public ed25519.PublicKey) Verifier {
	public = append(ed25519.PublicKey(nil), public...)
	kid := keyID(public)
	return lookupVerifier(func(_ context.Context, given string) (ed25519.PublicKey, error) {
		if given != kid || len(public) != ed25519.PublicKeySize {
			return nil, errUnknownKey
		}
		return public, nil
	})
}

func (v lookupVerifier) Verify(ctx context.Context, raw, expectedType string) (*Claims, error) {
	claims := &Claims{}
	_, err := jwt.ParseWithClaims(raw, claims, func(tok *jwt.Token) (any, error) {
		kid, ok := tok.Header["kid"].(string)
		if !ok || kid == "" {
			return nil, errUnknownKey
		}
		return v(ctx, kid)
	}, jwt.WithValidMethods([]string{"EdDSA"}), jwt.WithExpirationRequired(), jwt.WithIssuer(Issuer))
	if err != nil {
		return nil, fmt.Errorf("verify JWT: %w", err)
	}
	if (expectedType != Access && expectedType != Refresh) || claims.TokenType != expectedType {
		return nil, ErrTokenType
	}
	if strings.TrimSpace(claims.ID) == "" {
		return nil, ErrMissingID
	}
	return claims, nil
}
