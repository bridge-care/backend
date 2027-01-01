package servicehost

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/platform/identitycopy"
)

func RunCommand(args []string, migrations fs.FS, name string, republish func([]string) error) error {
	if len(args) != 1 || args[0] != "seed" {
		return republish(args)
	}
	cfg := config.Config{AppEnv: os.Getenv("APP_ENV")}
	if !cfg.IsDevOrTest() {
		return errors.New("seed is only available in development and test")
	}
	if name == "identity" {
		password := strings.TrimSpace(os.Getenv("USER_DEFAULT_PASSWORD"))
		if len(password) < 8 || len(password) > 72 {
			return errors.New("USER_DEFAULT_PASSWORD must contain 8-72 bytes")
		}
	}
	dbURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if dbURL == "" {
		return errors.New("DATABASE_URL must be configured")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	pool, err := database.NewPostgresPool(ctx, dbURL)
	if err != nil {
		return errors.New("connect seed postgres failed")
	}
	defer pool.Close()
	if err := database.RunServiceMigrations(ctx, pool, migrations); err != nil {
		return err
	}
	return database.SeedService(ctx, pool, name, identitycopy.AppendUser, identitycopy.AppendProvider)
}
