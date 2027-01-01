package adminhttp

import (
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/platform/response"
)

func ActorFromRequest(r *http.Request) audit.Actor {
	claims, ok := middleware.GetUserClaims(r.Context())
	if !ok {
		return audit.Actor{Role: "ADMIN", IPAddress: r.RemoteAddr, UserAgent: r.UserAgent()}
	}
	uid, _ := uuid.Parse(claims.UserID)
	return audit.Actor{
		UserID:    uid,
		Role:      claims.Role,
		IPAddress: r.RemoteAddr,
		UserAgent: r.UserAgent(),
	}
}

func ParseUUIDParam(w http.ResponseWriter, r *http.Request, name string) (uuid.UUID, bool) {
	id, err := uuid.Parse(chi.URLParam(r, name))
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_UUID", "Invalid identifier format", nil)
		return uuid.Nil, false
	}
	return id, true
}

func PositiveInt(raw string, fallback int) int {
	val, err := strconv.Atoi(raw)
	if err != nil || val <= 0 {
		return fallback
	}
	return val
}
