package consultation

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/authz"
	"github.com/bridge-care/backend/internal/platform/identitycopy"
)

func (r *Repository) IsOwnedByUser(ctx context.Context, fileID, userID uuid.UUID) (bool, error) {
	var uploader uuid.UUID
	err := identitycopy.WaitForRow(ctx, r.pool, `SELECT uploader_id FROM consultation_files WHERE id = $1`, []any{fileID}, &uploader)
	if errors.Is(err, identitycopy.ErrNotReady) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read consultation file ownership: %w", err)
	}
	return uploader == userID, nil
}

func (r *Repository) CanAccessAttachment(ctx context.Context, fileID uuid.UUID, sub authz.Subject) (bool, error) {
	fileURL := "/api/v1/uploads/" + fileID.String()
	query := `
		SELECT EXISTS (
			SELECT 1
			FROM consultation_messages cm
			JOIN consultations c ON c.id = cm.consultation_id
			WHERE cm.payload->>'file_url' = $1
			  AND (c.patient_id = $2 OR ($3::uuid IS NOT NULL AND c.doctor_id = $3))
		)
	`
	var allowed bool
	if err := r.pool.QueryRow(ctx, query, fileURL, sub.UserID, sub.ProviderID).Scan(&allowed); err != nil {
		return false, fmt.Errorf("check consultation file authorization error: %w", err)
	}
	return allowed, nil
}
