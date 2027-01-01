package consultation

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	contract "github.com/bridge-care/backend/internal/contracts/consultation"
	"github.com/bridge-care/backend/internal/platform/events"
	"github.com/bridge-care/backend/internal/platform/identitycopy"
)

func appendAttachment(ctx context.Context, tx pgx.Tx, consultationID uuid.UUID, fileURL string) error {
	matches := attachmentURLRegex.FindStringSubmatch(fileURL)
	if len(matches) == 0 {
		return nil
	}
	fileID, err := uuid.Parse(matches[1])
	if err != nil {
		return err
	}
	attachment := contract.Attachment{FileID: fileID, ConsultationID: consultationID}
	var hasDoctor bool
	if err := tx.QueryRow(ctx, `
		SELECT c.patient_id, p.user_id, c.doctor_id IS NOT NULL FROM consultations c
		LEFT JOIN consultation_providers p ON p.id = c.doctor_id
		WHERE c.id = $1`, consultationID).Scan(&attachment.PatientUserID, &attachment.DoctorUserID, &hasDoctor); err != nil {
		return fmt.Errorf("read attachment participants: %w", err)
	}
	if hasDoctor && attachment.DoctorUserID == nil {
		return fmt.Errorf("read attachment doctor: %w", identitycopy.ErrNotReady)
	}
	return events.Append(ctx, tx, "consultation", contract.AttachmentShared, consultationID.String(), attachment)
}

func RepublishAttachments(ctx context.Context, pool *pgxpool.Pool) error {
	return events.RepublishRows(ctx, pool, "consultation_messages", func(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
		var consultationID uuid.UUID
		var fileURL string
		if err := tx.QueryRow(ctx, `SELECT consultation_id, COALESCE(payload->>'file_url', '') FROM consultation_messages WHERE id = $1`, id).Scan(&consultationID, &fileURL); err != nil {
			return err
		}
		return appendAttachment(ctx, tx, consultationID, fileURL)
	})
}
