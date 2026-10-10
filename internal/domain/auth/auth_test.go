package auth

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/config"
)

type mockAuthRepo struct {
	usersByEmail map[string]*User
	usersByID    map[uuid.UUID]*User
}

func (m *mockAuthRepo) CreateUser(ctx context.Context, u *User) error {
	m.usersByEmail[u.Email] = u
	m.usersByID[u.ID] = u
	return nil
}

func (m *mockAuthRepo) GetUserByEmail(ctx context.Context, email string) (*User, error) {
	if u, ok := m.usersByEmail[email]; ok {
		return u, nil
	}
	return nil, ErrUserNotFound
}

func (m *mockAuthRepo) GetUserByID(ctx context.Context, id uuid.UUID) (*User, error) {
	if u, ok := m.usersByID[id]; ok {
		return u, nil
	}
	return nil, ErrUserNotFound
}

func TestRegisterAndLogin(t *testing.T) {
	repo := &mockAuthRepo{
		usersByEmail: make(map[string]*User),
		usersByID:    make(map[uuid.UUID]*User),
	}
	cfg := &config.Config{
		JWTSecret:              "test-jwt-secret",
		JWTExpiryMinutes:       15,
		RefreshTokenExpiryDays: 7,
	}
	svc := NewService(repo, cfg)

	regReq := &RegisterRequest{
		Email:       "sarah@bridgecare.id",
		Password:    "Password123!",
		FullName:    "Sarah Santoso",
		PhoneNumber: "+62811223344",
		Role:        "PATIENT",
	}

	user, err := svc.Register(context.Background(), regReq)
	if err != nil {
		t.Fatalf("unexpected register error: %v", err)
	}

	if user.Email != "sarah@bridgecare.id" {
		t.Fatalf("unexpected user email: %s", user.Email)
	}

	_, err = svc.Register(context.Background(), regReq)
	if err != ErrUserAlreadyExists {
		t.Fatalf("expected ErrUserAlreadyExists, got %v", err)
	}

	loginResp, refreshCookie, err := svc.Login(context.Background(), &LoginRequest{
		Email:    "sarah@bridgecare.id",
		Password: "Password123!",
	})
	if err != nil {
		t.Fatalf("unexpected login error: %v", err)
	}

	if loginResp.AccessToken == "" || refreshCookie == "" {
		t.Fatalf("expected non-empty tokens")
	}

	_, _, err = svc.Login(context.Background(), &LoginRequest{
		Email:    "sarah@bridgecare.id",
		Password: "WrongPassword",
	})
	if err != ErrInvalidCredentials {
		t.Fatalf("expected ErrInvalidCredentials, got %v", err)
	}

	refreshResp, err := svc.RefreshToken(context.Background(), refreshCookie)
	if err != nil {
		t.Fatalf("unexpected refresh error: %v", err)
	}
	if refreshResp.AccessToken == "" {
		t.Fatalf("expected non-empty access token on refresh")
	}
}
