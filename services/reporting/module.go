package reporting

import (
	"embed"
	"io/fs"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bridge-care/backend/internal/platform/servicehost"
	"github.com/bridge-care/backend/services/reporting/internal/reporting"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

func Migrations() fs.FS {
	source, _ := fs.Sub(migrationFiles, "migrations")
	return source
}

func New(pool *pgxpool.Pool, auth func(http.Handler) http.Handler) servicehost.Module {
	handler := reporting.NewHandler(reporting.NewService(reporting.NewRepository(pool)))
	return servicehost.Module{
		Routes:        func(r chi.Router) { handler.RegisterAdminRoutes(r, auth) },
		Subscriptions: reporting.Subscriptions(),
	}
}
