package notification

import (
	"context"
	"embed"
	"io/fs"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/servicehost"
	delivery "github.com/bridge-care/backend/services/notification/internal/delivery"
	transport "github.com/bridge-care/backend/services/notification/internal/transport"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

func Migrations() fs.FS {
	source, _ := fs.Sub(migrationFiles, "migrations")
	return source
}

func New(pool *pgxpool.Pool, cfg *config.Config, sender delivery.Sender) servicehost.Module {
	return servicehost.Module{
		Subscriptions: delivery.Subscriptions(),
		Jobs: []func(context.Context){func(ctx context.Context) {
			activeSender := sender
			if activeSender == nil {
				activeSender = transport.NewNotificationService(ctx, transport.Config{
					FirebaseCredentialsFile: cfg.FirebaseCredentialsFile,
					SMTPHost:                cfg.SMTPHost, SMTPPort: cfg.SMTPPort, SMTPUser: cfg.SMTPUser,
					SMTPPassword: cfg.SMTPPassword, SMTPFromEmail: cfg.SMTPFromEmail, SMTPFromName: cfg.SMTPFromName,
				}, pool)
			}
			delivery.NewWorker(pool, activeSender).Run(ctx)
		}},
	}
}
