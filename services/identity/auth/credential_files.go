package auth

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func protectCredentialFiles(ctx context.Context, tx pgx.Tx, owner uuid.UUID, req *UpdateProfileRequest) error {
	for _, doc := range []struct {
		url     *string
		purpose string
	}{{req.STRDocumentURL, "STR"}, {req.SIPDocumentURL, "SIP"}} {
		if doc.url == nil {
			continue
		}
		match := uploadURLRegex.FindStringSubmatch(*doc.url)
		if len(match) != 2 {
			return ErrValidation
		}
		id, err := uuid.Parse(match[1])
		if err != nil {
			return ErrValidation
		}
		result, err := tx.Exec(ctx, `UPDATE uploaded_files SET purpose = CASE WHEN purpose IN ('STR', 'SIP') THEN purpose ELSE $3 END WHERE id = $1 AND uploader_id = $2`, id, owner, doc.purpose)
		if err != nil {
			return fmt.Errorf("protect provider credential: %w", err)
		}
		if result.RowsAffected() != 1 {
			return ErrValidation
		}
	}
	return nil
}
