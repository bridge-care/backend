package notification

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/mail"
	"net/smtp"
	"os"
	"strconv"
	"strings"
	"time"

	firebase "firebase.google.com/go/v4"
	"firebase.google.com/go/v4/messaging"
	"github.com/bridge-care/backend/internal/platform/identitycopy"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/api/option"
)

type Config struct {
	FirebaseCredentialsFile string
	SMTPHost                string
	SMTPPort                int
	SMTPUser                string
	SMTPPassword            string
	SMTPFromEmail           string
	SMTPFromName            string
}

type Service interface {
	SendPush(ctx context.Context, userID uuid.UUID, title, body string, data map[string]string) error
	SendEmail(ctx context.Context, toEmail, subject, htmlBody string) error
	RegisterDeviceToken(ctx context.Context, userID uuid.UUID, fcmToken, deviceType string) error
	UnregisterDeviceToken(ctx context.Context, userID uuid.UUID, fcmToken string) error
}

type NotificationService struct {
	cfg       Config
	db        *pgxpool.Pool
	fcmClient *messaging.Client
}

func NewNotificationService(ctx context.Context, cfg Config, db *pgxpool.Pool) *NotificationService {
	svc := &NotificationService{
		cfg: cfg,
		db:  db,
	}

	if cfg.FirebaseCredentialsFile != "" {
		if _, err := os.Stat(cfg.FirebaseCredentialsFile); err == nil {
			opt := option.WithAuthCredentialsFile(option.ServiceAccount, cfg.FirebaseCredentialsFile)
			app, err := firebase.NewApp(ctx, nil, opt)
			if err != nil {
				slog.Warn("firebase_app_init_failed")
			} else {
				client, err := app.Messaging(ctx)
				if err != nil {
					slog.Warn("firebase_messaging_client_failed")
				} else {
					svc.fcmClient = client
					slog.Info("firebase_messaging_initialized")
				}
			}
		} else {
			slog.Warn("firebase_credentials_not_found")
		}
	}

	return svc
}

func (s *NotificationService) RegisterDeviceToken(ctx context.Context, userID uuid.UUID, fcmToken, deviceType string) error {
	if s.db == nil {
		return nil
	}
	if deviceType == "" {
		deviceType = "WEB"
	}

	query := `
		INSERT INTO device_tokens (user_id, fcm_token, device_type, is_active, updated_at)
		VALUES ($1, $2, $3, TRUE, CURRENT_TIMESTAMP)
		ON CONFLICT (user_id, fcm_token)
		DO UPDATE SET is_active = TRUE, updated_at = CURRENT_TIMESTAMP
	`
	const identityQuery = `SELECT 1 FROM notification_users WHERE id=$1`
	if err := identitycopy.WaitForMatch(ctx, s.db, identityQuery, userID); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := identitycopy.RequireRow(ctx, tx, identityQuery+` FOR KEY SHARE`, userID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, query, userID, fcmToken, deviceType)
		return err
	})
}

func (s *NotificationService) UnregisterDeviceToken(ctx context.Context, userID uuid.UUID, fcmToken string) error {
	if s.db == nil {
		return nil
	}
	query := `
		UPDATE device_tokens
		SET is_active = FALSE, updated_at = CURRENT_TIMESTAMP
		WHERE user_id = $1 AND fcm_token = $2
	`
	_, err := s.db.Exec(ctx, query, userID, fcmToken)
	return err
}

func (s *NotificationService) Configured(channel string) bool {
	switch channel {
	case "EMAIL":
		return s.cfg.SMTPHost != ""
	case "FCM":
		return s.cfg.FirebaseCredentialsFile != ""
	default:
		return false
	}
}

var ErrSkipped = errors.New("notification channel disabled or has no recipient")

func (s *NotificationService) SendPush(ctx context.Context, userID uuid.UUID, title, body string, data map[string]string) error {
	if err := s.checkFCM(); err != nil {
		return err
	}
	if s.db == nil {
		return errors.New("notification store unavailable")
	}
	rows, err := s.db.Query(ctx, `SELECT fcm_token FROM device_tokens WHERE user_id=$1 AND is_active`, userID)
	if err != nil {
		return err
	}
	tokens, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	if len(tokens) == 0 {
		return ErrSkipped
	}
	for _, token := range tokens {
		if err := s.SendDevice(ctx, token, title, body, data); err != nil {
			return err
		}
	}
	return nil
}

func (s *NotificationService) SendDevice(ctx context.Context, token, title, body string, data map[string]string) error {
	if err := s.checkFCM(); err != nil {
		return err
	}
	_, err := s.fcmClient.Send(ctx, &messaging.Message{Token: token, Notification: &messaging.Notification{Title: title, Body: body}, Data: data})
	return err
}

func (s *NotificationService) checkFCM() error {
	if !s.Configured("FCM") {
		return ErrSkipped
	}
	if s.fcmClient == nil {
		return errors.New("FCM client is not initialized")
	}
	return nil
}

func (s *NotificationService) SendEmail(ctx context.Context, toEmail, subject, htmlBody string) error {
	to, err := validateEmailAddress(toEmail)
	if err != nil {
		return err
	}
	if hasCRLF(subject) || hasCRLF(s.cfg.SMTPFromName) {
		return errors.New("invalid email header characters")
	}
	if !s.Configured("EMAIL") {
		return ErrSkipped
	}
	if s.cfg.SMTPPort < 1 || s.cfg.SMTPPort > 65535 {
		return errors.New("invalid SMTP port")
	}
	from := s.cfg.SMTPFromEmail
	if from == "" {
		from = s.cfg.SMTPUser
	}
	from, err = validateEmailAddress(from)
	if err != nil {
		return err
	}
	addr := net.JoinHostPort(s.cfg.SMTPHost, strconv.Itoa(s.cfg.SMTPPort))
	dialer := net.Dialer{Timeout: 15 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	deadline := time.Now().Add(15 * time.Second)
	if t, ok := ctx.Deadline(); ok && t.Before(deadline) {
		deadline = t
	}
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	client, err := smtp.NewClient(conn, s.cfg.SMTPHost)
	if err != nil {
		return err
	}
	return s.deliverEmail(client, from, to, subject, htmlBody)
}

func (s *NotificationService) deliverEmail(client *smtp.Client, from, to, subject, body string) error {
	if ok, _ := client.Extension("STARTTLS"); ok {
		if err := client.StartTLS(&tls.Config{ServerName: s.cfg.SMTPHost, MinVersion: tls.VersionTLS12}); err != nil {
			return err
		}
	}
	if s.cfg.SMTPUser != "" && s.cfg.SMTPPassword != "" {
		if err := client.Auth(smtp.PlainAuth("", s.cfg.SMTPUser, s.cfg.SMTPPassword, s.cfg.SMTPHost)); err != nil {
			return err
		}
	}
	if err := client.Mail(from); err != nil {
		return err
	}
	if err := client.Rcpt(to); err != nil {
		return err
	}
	data, err := client.Data()
	if err != nil {
		return err
	}
	sender := mail.Address{Name: s.cfg.SMTPFromName, Address: from}
	if _, err := fmt.Fprintf(data, "From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/html; charset=UTF-8\r\n\r\n%s", sender.String(), to, subject, body); err != nil {
		return err
	}
	if err := data.Close(); err != nil {
		return err
	}
	_ = client.Quit()
	return nil
}

func validateEmailAddress(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || hasCRLF(raw) {
		return "", fmt.Errorf("invalid email address")
	}
	parsed, err := mail.ParseAddress(trimmed)
	if err != nil || parsed.Address != trimmed {
		return "", fmt.Errorf("invalid email address")
	}
	return trimmed, nil
}

func hasCRLF(s string) bool {
	return strings.ContainsAny(s, "\r\n")
}

func redactToken(tok string) string {
	if len(tok) <= 6 {
		return "[redacted]"
	}
	return "..." + tok[len(tok)-6:]
}
