package notification

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/testutil"
)

func startFakeSMTP(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake smtp: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go handleFakeSMTPConn(conn)
		}
	}()
	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("expected TCPAddr, got %T", ln.Addr())
	}
	return tcpAddr.Port
}

func handleFakeSMTPConn(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	_, _ = conn.Write([]byte("220 localhost ESMTP\r\n"))
	sc := bufio.NewScanner(conn)
	inData := false
	for sc.Scan() {
		line := sc.Text()
		if inData {
			if line == "." {
				inData = false
				_, _ = conn.Write([]byte("250 OK\r\n"))
			}
			continue
		}
		upper := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
			_, _ = conn.Write([]byte("250-localhost\r\n250 OK\r\n"))
		case strings.HasPrefix(upper, "MAIL FROM"), strings.HasPrefix(upper, "RCPT TO"):
			_, _ = conn.Write([]byte("250 OK\r\n"))
		case strings.HasPrefix(upper, "DATA"):
			inData = true
			_, _ = conn.Write([]byte("354 Start mail input\r\n"))
		case strings.HasPrefix(upper, "QUIT"):
			_, _ = conn.Write([]byte("221 Bye\r\n"))
			return
		default:
			_, _ = conn.Write([]byte("250 OK\r\n"))
		}
	}
}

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
	if err := svc.UnregisterDeviceToken(context.Background(), userID, "mock-fcm-token-123"); err != nil {
		t.Fatalf("expected nil error on mock db token unregister, got: %v", err)
	}
	if err := svc.SendEmail(context.Background(), "test@bridgecare.id", "Subject", "<p>Body</p>"); err != nil {
		t.Fatalf("expected nil error when smtp fails softly, got: %v", err)
	}
}

func TestNotificationDBTokensAndSMTPDelivery(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	ctx := context.Background()
	if err := database.SeedAll(ctx, env.PGPool); err != nil {
		t.Fatalf("seed db error: %v", err)
	}
	smtpPort := startFakeSMTP(t)
	cfg := Config{
		SMTPHost:      "127.0.0.1",
		SMTPPort:      smtpPort,
		SMTPFromEmail: "no-reply@bridgecare.local",
		SMTPFromName:  "Bridge Care",
	}
	svc := NewNotificationService(ctx, cfg, env.PGPool)
	patientID := uuid.MustParse("60000000-0000-0000-0000-000000000006")
	if err := svc.RegisterDeviceToken(ctx, patientID, "token-e2e-abc", ""); err != nil {
		t.Fatalf("register device token error: %v", err)
	}
	if err := svc.SendPush(ctx, patientID, "Jadwal Konsultasi", "Dokter siap bergabung", map[string]string{"type": "CONSULT"}); err != nil {
		t.Fatalf("send push error: %v", err)
	}
	if err := svc.UnregisterDeviceToken(ctx, patientID, "token-e2e-abc"); err != nil {
		t.Fatalf("unregister device token error: %v", err)
	}
	if err := svc.SendEmail(ctx, "sarah.santoso@bridgecare.id", fmt.Sprintf("Konfirmasi %s", "TC-01"), "<p>Halo Sarah</p>"); err != nil {
		t.Fatalf("send email via fake smtp error: %v", err)
	}

	var count int
	_ = env.PGPool.QueryRow(ctx, `SELECT COUNT(*) FROM notification_logs`).Scan(&count)
	if count < 2 {
		t.Fatalf("expected >= 2 logged notifications, got %d", count)
	}

	tmpCreds := filepath.Join(t.TempDir(), "bad-firebase.json")
	_ = os.WriteFile(tmpCreds, []byte("{invalid-json}"), 0600)
	failSvc := NewNotificationService(ctx, Config{
		FirebaseCredentialsFile: tmpCreds,
		SMTPHost:                "127.0.0.1",
		SMTPPort:                1,
		SMTPUser:                "user",
		SMTPPassword:            "pass",
	}, env.PGPool)
	_ = failSvc.SendEmail(ctx, "fail@bridgecare.id", "Fail", "<p>fail</p>")
}
