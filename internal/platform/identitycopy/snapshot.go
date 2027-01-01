package identitycopy

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/platform/events"
)

const (
	source                      = "identity"
	userChanged                 = "user_changed"
	providerChanged             = "provider_changed"
	fileUploaded                = "file_uploaded"
	userColumns                 = "id, role, is_active, full_name, email, phone_number"
	providerColumns             = "id, user_id, is_verified, specialization, str_number, hourly_rate, bio, rating, total_reviews"
	consultationProviderColumns = "id, user_id, is_verified, hourly_rate"
	fileColumns                 = "id, uploader_id"
	users                       = "users"
	providers                   = "healthcare_providers"
	files                       = "uploaded_files"
)

type userSnapshot struct {
	ID       uuid.UUID `json:"id"`
	Role     string    `json:"role"`
	Active   bool      `json:"is_active"`
	FullName string    `json:"full_name"`
	Email    string    `json:"email"`
	Phone    string    `json:"phone_number"`
}

type providerSnapshot struct {
	VerificationStatus string          `json:"verification_status"`
	ID                 uuid.UUID       `json:"id"`
	UserID             uuid.UUID       `json:"user_id"`
	Verified           bool            `json:"is_verified"`
	Specialization     string          `json:"specialization"`
	STR                string          `json:"str_number"`
	Rate               decimal.Decimal `json:"hourly_rate"`
	Bio                *string         `json:"bio"`
	Rating             decimal.Decimal `json:"rating"`
	Reviews            int             `json:"total_reviews"`
}

type fileSnapshot struct {
	ID         uuid.UUID `json:"id"`
	UploaderID uuid.UUID `json:"uploader_id"`
}

func LockUser(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	var locked uuid.UUID
	return tx.QueryRow(ctx, `SELECT id FROM users WHERE id = $1 FOR NO KEY UPDATE`, id).Scan(&locked)
}

func AppendUser(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	var s userSnapshot
	err := tx.QueryRow(ctx, `SELECT `+userColumns+` FROM users WHERE id = $1 FOR NO KEY UPDATE`, id).
		Scan(&s.ID, &s.Role, &s.Active, &s.FullName, &s.Email, &s.Phone)
	return appendSnapshot(ctx, tx, userChanged, id, s, err)
}

func AppendProvider(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	var s providerSnapshot
	err := tx.QueryRow(ctx, `SELECT `+providerColumns+`, verification_status FROM healthcare_providers WHERE id = $1 FOR NO KEY UPDATE`, id).
		Scan(&s.ID, &s.UserID, &s.Verified, &s.Specialization, &s.STR, &s.Rate, &s.Bio, &s.Rating, &s.Reviews, &s.VerificationStatus)
	return appendSnapshot(ctx, tx, providerChanged, id, s, err)
}

func AppendFile(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	var s fileSnapshot
	err := tx.QueryRow(ctx, `SELECT `+fileColumns+` FROM uploaded_files WHERE id = $1 FOR NO KEY UPDATE`, id).
		Scan(&s.ID, &s.UploaderID)
	return appendSnapshot(ctx, tx, fileUploaded, id, s, err)
}

func appendSnapshot(ctx context.Context, tx pgx.Tx, name string, id uuid.UUID, snapshot any, err error) error {
	if err != nil {
		return fmt.Errorf("read identity snapshot %s: %w", name, err)
	}
	return events.Append(ctx, tx, source, name, id.String(), snapshot)
}
