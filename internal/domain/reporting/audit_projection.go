package reporting

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/platform/events"
)

func projectAudit(ctx context.Context, tx pgx.Tx, e events.Event) error {
	var row audit.Entry
	if err := e.Decode(&row); err != nil {
		return err
	}
	actor := "SYSTEM"
	if row.UserID != nil {
		actor = row.UserID.String()
	} else if row.UserRole == "ANONYMOUS" {
		actor = "ANONYMOUS"
	}
	_, err := tx.Exec(ctx, `INSERT INTO audit_logs (event_id,user_id,actor_name,user_role,action,description,entity_type,entity_id,changes,ip_address,user_agent,created_at)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) ON CONFLICT (event_id) DO NOTHING`, e.ID, row.UserID, actor, row.UserRole, row.Action, row.Action+" "+row.EntityID, row.EntityType, row.EntityID, row.Changes, row.IPAddress, row.UserAgent, e.OccurredAt)
	return err
}
