package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bridge-care/backend/internal/platform/authz"
	"github.com/bridge-care/backend/internal/platform/identitycopy"
)

var (
	ErrFileNotFound  = errors.New("uploaded file not found")
	ErrFileForbidden = errors.New("forbidden access to uploaded file")
)

type FileMetadata struct {
	ID             uuid.UUID
	UploaderID     uuid.UUID
	StoredFilename string
	MIMEType       string
	SizeBytes      int64
	Purpose        string
	CreatedAt      time.Time
}

type Repository struct {
	pool *pgxpool.Pool
}

func NewRepository(pool *pgxpool.Pool) *Repository {
	return &Repository{pool: pool}
}

func (r *Repository) InsertFile(ctx context.Context, meta *FileMetadata) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin file metadata transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	query := `
		INSERT INTO uploaded_files (id, uploader_id, stored_filename, mime_type, size_bytes, purpose, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`
	_, err = tx.Exec(ctx, query, meta.ID, meta.UploaderID, meta.StoredFilename, meta.MIMEType, meta.SizeBytes, meta.Purpose, meta.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert uploaded file metadata error: %w", err)
	}
	if err := identitycopy.AppendFile(ctx, tx, meta.ID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *Repository) GetFileForAuthorizedUser(ctx context.Context, fileID uuid.UUID, sub authz.Subject) (*FileMetadata, error) {
	query := `
		SELECT id, uploader_id, stored_filename, mime_type, size_bytes, purpose, created_at
		FROM uploaded_files
		WHERE id = $1
	`
	var meta FileMetadata
	if err := r.pool.QueryRow(ctx, query, fileID).Scan(
		&meta.ID, &meta.UploaderID, &meta.StoredFilename, &meta.MIMEType, &meta.SizeBytes, &meta.Purpose, &meta.CreatedAt,
	); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrFileNotFound
		}
		return nil, fmt.Errorf("query uploaded file error: %w", err)
	}

	if sub.Role == "ADMIN" || meta.UploaderID == sub.UserID {
		return &meta, nil
	}

	allowed, err := r.isConsultationParticipantForFile(ctx, fileID, sub)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, ErrFileForbidden
	}
	return &meta, nil
}

func (r *Repository) isConsultationParticipantForFile(ctx context.Context, fileID uuid.UUID, sub authz.Subject) (bool, error) {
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

func (r *Repository) IsOwnedByUser(ctx context.Context, fileID uuid.UUID, userID uuid.UUID) (bool, error) {
	var owned bool
	if err := r.pool.QueryRow(
		ctx,
		"SELECT EXISTS (SELECT 1 FROM uploaded_files WHERE id = $1 AND uploader_id = $2)",
		fileID, userID,
	).Scan(&owned); err != nil {
		return false, fmt.Errorf("check uploaded file ownership error: %w", err)
	}
	return owned, nil
}
