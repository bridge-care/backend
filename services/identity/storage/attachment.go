package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	contract "github.com/bridge-care/backend/internal/contracts/consultation"
	"github.com/bridge-care/backend/internal/platform/authz"
	"github.com/bridge-care/backend/internal/platform/events"
	"github.com/bridge-care/backend/internal/platform/identitycopy"
)

func AttachmentSubscription() events.Subscription {
	return events.Subscription{
		Consumer: "identity_attachments",
		Source:   "consultation",
		Names:    []string{contract.AttachmentShared},
		Handler:  applyAttachment,
	}
}

func applyAttachment(ctx context.Context, tx pgx.Tx, event events.Event) error {
	var item contract.Attachment
	if err := event.Decode(&item); err != nil {
		return err
	}
	if item.FileID == uuid.Nil || item.ConsultationID == uuid.Nil || item.PatientUserID == uuid.Nil || event.AggregateID != item.ConsultationID.String() {
		return events.ErrInvalidEvent
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO identity_attachment_grants (file_id, consultation_id, user_id, is_doctor)
		SELECT f.id, $2, u.id, p.is_doctor
		FROM uploaded_files f
		CROSS JOIN (VALUES ($3::uuid, FALSE), ($4::uuid, TRUE)) AS p(user_id, is_doctor)
		JOIN users u ON u.id = p.user_id
		WHERE f.id = $1 AND f.purpose NOT IN ('STR', 'SIP')
		ON CONFLICT DO NOTHING`, item.FileID, item.ConsultationID, item.PatientUserID, item.DoctorUserID)
	return err
}

func (r *Repository) canDownloadAttachment(ctx context.Context, fileID uuid.UUID, sub authz.Subject) (bool, error) {
	waitCtx, cancel := context.WithTimeout(ctx, 700*time.Millisecond)
	defer cancel()
	var allowed bool
	err := identitycopy.WaitForRow(waitCtx, r.pool, `
		SELECT CASE WHEN f.purpose IN ('STR', 'SIP') THEN FALSE ELSE TRUE END
		FROM uploaded_files f
		WHERE f.id = $1 AND (f.purpose IN ('STR', 'SIP') OR EXISTS (
			SELECT 1 FROM identity_attachment_grants g WHERE g.file_id = f.id AND g.user_id = $2 AND
			(NOT g.is_doctor OR EXISTS (SELECT 1 FROM healthcare_providers p WHERE p.user_id = g.user_id AND p.id = $3))
		))`, []any{fileID, sub.UserID, sub.ProviderID}, &allowed)
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read attachment grant: %w", err)
	}
	return allowed, nil
}
