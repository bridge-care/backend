package notification

import (
	"context"
	"testing"

	"github.com/google/uuid"
)

func TestNotificationServiceInitialization(t *testing.T) {
	cfg := Config{
		FirebaseCredentialsFile: "non-existent-firebase.json",
		SMTPHost:                "localhost",
		SMTPPort:                1025,
		SMTPFromEmail:           "no-reply@bridgecare.local",
		SMTPFromName:            "Bridge Care Platform",
	}

	svc := NewNotificationService(context.Background(), cfg, nil)
	if svc == nil {
		t.Fatal("expected non-nil NotificationService")
	}

	userID := uuid.New()
	err := svc.SendPush(context.Background(), userID, "Emergency Alert", "Ambulance arriving in 5 mins", nil)
	if err != nil {
		t.Fatalf("expected nil error on simulated push, got: %v", err)
	}

	err = svc.RegisterDeviceToken(context.Background(), userID, "mock-fcm-token-123", "WEB")
	if err != nil {
		t.Fatalf("expected nil error on mock db token register, got: %v", err)
	}
}
