package notification

import (
	"context"
	"fmt"
	"log/slog"
	"net/mail"
	"net/smtp"
	"os"
	"strings"

	firebase "firebase.google.com/go/v4"
	"firebase.google.com/go/v4/messaging"
	"github.com/google/uuid"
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
				slog.Warn("firebase_app_init_failed", slog.String("error", err.Error()))
			} else {
				client, err := app.Messaging(ctx)
				if err != nil {
					slog.Warn("firebase_messaging_client_failed", slog.String("error", err.Error()))
				} else {
					svc.fcmClient = client
					slog.Info("firebase_messaging_initialized")
				}
			}
		} else {
			slog.Warn("firebase_credentials_not_found", slog.String("file", cfg.FirebaseCredentialsFile))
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
	_, err := s.db.Exec(ctx, query, userID, fcmToken, deviceType)
	return err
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

func (s *NotificationService) SendPush(ctx context.Context, userID uuid.UUID, title, body string, data map[string]string) error {
	var tokens []string
	if s.db != nil {
		query := `
			SELECT fcm_token
			FROM device_tokens
			WHERE user_id = $1 AND is_active = TRUE
		`
		rows, err := s.db.Query(ctx, query, userID)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var tok string
				if err := rows.Scan(&tok); err == nil {
					tokens = append(tokens, tok)
				}
			}
		}
	}

	status := "SENT"
	var errReason string

	if s.fcmClient != nil && len(tokens) > 0 {
		for _, tok := range tokens {
			msg := &messaging.Message{
				Token: tok,
				Notification: &messaging.Notification{
					Title: title,
					Body:  body,
				},
				Data: data,
			}
			if _, err := s.fcmClient.Send(ctx, msg); err != nil {
				slog.Warn("fcm_send_token_failed", slog.String("error", err.Error()), slog.String("token_hint", redactToken(tok)))
				status = "FAILED"
				errReason = err.Error()
			}
		}
	} else {
		slog.Info("fcm_simulated_dispatch",
			slog.String("user_id", userID.String()),
			slog.String("title", title),
			slog.Int("tokens_count", len(tokens)),
		)
	}

	s.logNotification(ctx, &userID, "FCM", userID.String(), title, body, status, errReason)
	return nil
}

func (s *NotificationService) SendEmail(ctx context.Context, toEmail, subject, htmlBody string) error {
	cleanTo, err := validateEmailAddress(toEmail)
	if err != nil {
		return err
	}
	if hasCRLF(subject) || hasCRLF(s.cfg.SMTPFromName) {
		return fmt.Errorf("invalid email header characters")
	}

	status := "SENT"
	var errReason string

	if s.cfg.SMTPHost != "" && s.cfg.SMTPPort > 0 {
		addr := fmt.Sprintf("%s:%d", s.cfg.SMTPHost, s.cfg.SMTPPort)
		from := s.cfg.SMTPFromEmail
		if from == "" {
			from = s.cfg.SMTPUser
		}
		cleanFrom, fromErr := validateEmailAddress(from)
		if fromErr != nil {
			return fromErr
		}

		headers := make(map[string]string)
		headers["From"] = fmt.Sprintf("%s <%s>", s.cfg.SMTPFromName, cleanFrom)
		headers["To"] = cleanTo
		headers["Subject"] = subject
		headers["MIME-Version"] = "1.0"
		headers["Content-Type"] = "text/html; charset=UTF-8"

		var msgBuilder strings.Builder
		for k, v := range headers {
			_, _ = fmt.Fprintf(&msgBuilder, "%s: %s\r\n", k, v)
		}
		msgBuilder.WriteString("\r\n")
		msgBuilder.WriteString(htmlBody)

		var auth smtp.Auth
		if s.cfg.SMTPUser != "" && s.cfg.SMTPPassword != "" {
			auth = smtp.PlainAuth("", s.cfg.SMTPUser, s.cfg.SMTPPassword, s.cfg.SMTPHost)
		}

		err := smtp.SendMail(addr, auth, cleanFrom, []string{cleanTo}, []byte(msgBuilder.String()))
		if err != nil {
			slog.Warn("smtp_send_email_failed", slog.String("error", err.Error()), slog.String("to", cleanTo))
			status = "FAILED"
			errReason = err.Error()
		} else {
			slog.Info("smtp_email_sent_successfully", slog.String("to", cleanTo), slog.String("subject", subject))
		}
	} else {
		slog.Info("smtp_simulated_dispatch",
			slog.String("to", cleanTo),
			slog.String("subject", subject),
		)
	}

	s.logNotification(ctx, nil, "EMAIL", cleanTo, subject, htmlBody, status, errReason)
	return nil
}

func validateEmailAddress(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || hasCRLF(trimmed) {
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

func (s *NotificationService) logNotification(ctx context.Context, userID *uuid.UUID, channel, recipient, title, content, status, errReason string) {
	if s.db == nil {
		return
	}
	query := `
		INSERT INTO notification_logs (user_id, channel, recipient, title, content, status, error_reason)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`
	_, _ = s.db.Exec(ctx, query, userID, channel, recipient, title, content, status, errReason)
}
