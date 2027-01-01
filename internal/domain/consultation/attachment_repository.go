package consultation

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/identitycopy"
)

func (r *Repository) IsOwnedByUser(ctx context.Context, fileID, userID uuid.UUID) (bool, error) {
	var uploader uuid.UUID
	err := identitycopy.WaitForRow(ctx, func(ctx context.Context) error {
		return r.pool.QueryRow(ctx, `SELECT uploader_id FROM consultation_files WHERE id = $1`, fileID).Scan(&uploader)
	})
	if errors.Is(err, identitycopy.ErrNotReady) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read consultation file ownership: %w", err)
	}
	return uploader == userID, nil
}
