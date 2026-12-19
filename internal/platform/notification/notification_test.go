package notification

import (
	"context"
	"strings"
	"testing"
)

func TestSendEmailRejectsCRLFAndInvalidAddress(t *testing.T) {
	svc := NewNotificationService(context.Background(), Config{}, nil)

	if err := svc.SendEmail(context.Background(), "victim@example.com\r\nBcc: evil@example.com", "Test", "<p>Hi</p>"); err == nil {
		t.Fatalf("expected CRLF in recipient rejected")
	}
	if err := svc.SendEmail(context.Background(), "user@example.com", "Hello\r\nInjected: 1", "<p>Hi</p>"); err == nil {
		t.Fatalf("expected CRLF in subject rejected")
	}
	if err := svc.SendEmail(context.Background(), "not-an-email", "Test", "<p>Hi</p>"); err == nil {
		t.Fatalf("expected invalid email rejected")
	}
	if got := redactToken("super-secret-fcm-token-123456"); strings.Contains(got, "super-secret") || !strings.HasSuffix(got, "123456") {
		t.Fatalf("unexpected redacted token: %s", got)
	}
	if got := redactToken("short"); got != "[redacted]" {
		t.Fatalf("expected full redaction for short token, got %s", got)
	}
}
