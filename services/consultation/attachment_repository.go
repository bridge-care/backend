package consultation

import (
	"context"

	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/identitycopy"
)

func (r *Repository) IsOwnedByUser(ctx context.Context, fileID, userID uuid.UUID) (bool, error) {
	var uploader uuid.UUID
	err := identitycopy.WaitForRow(ctx, r.pool, `SELECT uploader_id FROM consultation_files WHERE id = $1`, []any{fileID}, &uploader)
	if err != nil {
		return false, err
	}
	return uploader == userID, nil
}
