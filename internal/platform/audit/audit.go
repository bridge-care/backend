package audit

import (
	"context"
	"github.com/bridge-care/backend/internal/platform/events"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"log/slog"
	"time"
)

const Recorded = "audit_recorded"

func Sources() []string {
	return []string{"identity", "booking", "consultation", "ambulance", "payment", "reporting"}
}

type Entry struct {
	UserID     *uuid.UUID     `json:"user_id"`
	UserRole   string         `json:"user_role"`
	Action     string         `json:"action"`
	EntityType string         `json:"entity_type"`
	EntityID   string         `json:"entity_id"`
	Changes    map[string]any `json:"changes"`
	IPAddress  string         `json:"ip_address"`
	UserAgent  string         `json:"user_agent"`
}

type Record struct {
	ID          uuid.UUID      `json:"id"`
	UserID      *uuid.UUID     `json:"user_id"`
	ActorName   string         `json:"actor_name"`
	UserRole    string         `json:"user_role"`
	Action      string         `json:"action"`
	Description string         `json:"description"`
	EntityType  string         `json:"entity_type"`
	EntityID    string         `json:"entity_id"`
	Changes     map[string]any `json:"changes"`
	IPAddress   string         `json:"ip_address"`
	UserAgent   string         `json:"user_agent"`
	CreatedAt   time.Time      `json:"created_at"`
}

type CursorFilter struct {
	Action     string
	EntityType string
	CursorTime *time.Time
	CursorID   *uuid.UUID
	Limit      int
}

type Logger interface{ RecordBestEffort(context.Context, Entry) }

type AuditService struct {
	db     *pgxpool.Pool
	source string
}

func NewAuditService(db *pgxpool.Pool, source string) *AuditService {
	return &AuditService{db: db, source: source}
}

func (s *AuditService) Record(ctx context.Context, entry Entry) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error { return Append(ctx, tx, s.source, entry) })
}

func (s *AuditService) RecordBestEffort(ctx context.Context, entry Entry) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	if err := s.Record(ctx, entry); err != nil {
		slog.Error("audit_event_failed", "action", entry.Action, "error", err.Error())
	}
}

func Append(ctx context.Context, tx pgx.Tx, source string, entry Entry) error {
	changes := make(map[string]any)
	for _, key := range []string{"role", "provider_id", "verification_reset", "order_id", "total_price", "from", "to", "summary_id", "price", "windows", "max_duration_seconds", "status", "total_fare", "amount", "verification_status", "base_rate", "is_active", "driver_id", "refunded_amount", "refund_reason"} {
		if value, ok := entry.Changes[key]; ok {
			changes[key] = value
		}
	}
	if entry.Action == "PROVIDER_REJECTED" {
		changes["reason"] = entry.Changes["reason"]
	}
	entry.Changes = changes
	entry.UserRole = clipString(entry.UserRole, 30)
	entry.Action = clipString(entry.Action, 30)
	entry.EntityType = clipString(entry.EntityType, 30)
	entry.EntityID = clipString(entry.EntityID, 64)
	entry.IPAddress = clipString(entry.IPAddress, 45)
	return events.Append(ctx, tx, source, Recorded, uuid.NewString(), entry)
}

func clipString(val string, maxLen int) string {
	runes := []rune(val)
	if len(runes) <= maxLen {
		return val
	}
	return string(runes[:maxLen])
}

type Actor struct {
	UserID    uuid.UUID
	Role      string
	IPAddress string
	UserAgent string
}

func (a Actor) Record(ctx context.Context, logger Logger, action, entityType, entityID string, changes map[string]any) {
	if logger != nil {
		logger.RecordBestEffort(ctx, a.Entry(action, entityType, entityID, changes))
	}
}

func (a Actor) Entry(action, entityType, entityID string, changes map[string]any) Entry {
	var id *uuid.UUID
	if a.UserID != uuid.Nil {
		id = &a.UserID
	}
	return Entry{UserID: id, UserRole: a.Role, Action: action, EntityType: entityType, EntityID: entityID, Changes: changes, IPAddress: a.IPAddress, UserAgent: a.UserAgent}
}
