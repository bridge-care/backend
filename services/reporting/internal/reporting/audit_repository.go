package reporting

import (
	"context"
	"encoding/json"

	"github.com/bridge-care/backend/internal/platform/audit"
)

func (r *Repository) ListCursor(ctx context.Context, f audit.CursorFilter) ([]audit.Record, bool, error) {
	if r.pool == nil {
		return []audit.Record{}, false, nil
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}

	query := `
		SELECT id, user_id, actor_name, user_role, action, description,
		       entity_type, entity_id, changes, ip_address, user_agent, created_at
		FROM audit_logs
		WHERE ($1 = '' OR action = $1)
		  AND ($2 = '' OR entity_type = $2)
		  AND ($3::timestamptz IS NULL OR $4::uuid IS NULL OR (created_at, id) < ($3, $4::uuid))
		ORDER BY created_at DESC, id DESC
		LIMIT $5
	`
	rows, err := r.pool.Query(ctx, query, f.Action, f.EntityType, f.CursorTime, f.CursorID, limit+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()

	records, err := scanAuditRows(rows)
	if err != nil {
		return nil, false, err
	}
	hasMore := len(records) > limit
	if hasMore {
		records = records[:limit]
	}
	return records, hasMore, nil
}

func scanAuditRows(rows interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
}) ([]audit.Record, error) {
	records := make([]audit.Record, 0)
	for rows.Next() {
		var r audit.Record
		var changesRaw []byte
		err := rows.Scan(
			&r.ID,
			&r.UserID,
			&r.ActorName,
			&r.UserRole,
			&r.Action,
			&r.Description,
			&r.EntityType,
			&r.EntityID,
			&changesRaw,
			&r.IPAddress,
			&r.UserAgent,
			&r.CreatedAt,
		)
		if err != nil {
			return nil, err
		}
		if len(changesRaw) > 0 {
			_ = json.Unmarshal(changesRaw, &r.Changes)
		}
		records = append(records, r)
	}
	return records, rows.Err()
}
