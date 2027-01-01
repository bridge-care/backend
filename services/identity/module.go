package identity

import (
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/events"
	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/platform/servicehost"
	"github.com/bridge-care/backend/internal/platform/sessionstate"
	"github.com/bridge-care/backend/internal/platform/token"
	"github.com/bridge-care/backend/services/identity/auth"
	"github.com/bridge-care/backend/services/identity/storage"
)

func New(pool *pgxpool.Pool, cache *redis.Client, cfg *config.Config, signer *token.Signer) servicehost.Module {
	files := storage.NewRepository(pool)
	service := auth.NewService(auth.NewRepository(pool), cfg, cache, signer)
	service.SetAuditLogger(audit.NewAuditService(pool, "identity"))
	service.SetFileOwnershipChecker(files)
	handler := auth.NewHandler(service, cfg.CookieSecure, cfg.RefreshTokenExpiryDays)
	uploads := storage.NewHandler(storage.NewFileStorage(cfg.UploadsDir, "/api/v1/uploads", 5<<20), files)
	publicKey := signer.PublicKey()
	authenticate := middleware.Authenticate(token.NewLocalVerifier(publicKey), sessionstate.New(cache))
	return servicehost.Module{Subscriptions: []events.Subscription{storage.AttachmentSubscription()}, Routes: func(r chi.Router) {
		r.Get(token.JWKSPath, token.NewJWKSHandler(publicKey))
		r.Group(func(r chi.Router) {
			r.Use(rateLimit(cache))
			handler.RegisterRoutes(r, authenticate)
			uploads.RegisterRoutes(r, authenticate)
		})
		handler.RegisterAdminRoutes(r, authenticate)
	}}
}
