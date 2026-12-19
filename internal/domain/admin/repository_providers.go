package admin

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Repository struct {
	pool *pgxpool.Pool
}

func NewRepository(pool *pgxpool.Pool) *Repository {
	return &Repository{pool: pool}
}

func pgErrCode(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

func (r *Repository) ListProviders(ctx context.Context, f ProviderFilter) ([]ProviderItem, int64, error) {
	var total int64
	if err := r.pool.QueryRow(ctx, `
		SELECT COUNT(*)
		FROM healthcare_providers hp
		JOIN users u ON u.id = hp.user_id
		WHERE ($1 = '' OR hp.verification_status = $1)
		  AND ($2 = '' OR u.role::text = $2)
	`, f.VerificationStatus, f.Role).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count providers error: %w", err)
	}

	rows, err := r.pool.Query(ctx, `
		SELECT hp.id, hp.user_id, u.full_name, u.email, u.phone_number, u.role::text,
		       hp.str_number, hp.sip_number, hp.str_document_url, hp.sip_document_url,
		       hp.specialization, hp.hourly_rate, hp.bio, hp.rating, hp.total_reviews,
		       hp.is_verified, hp.verification_status, hp.verified_at, hp.rejection_reason, hp.created_at
		FROM healthcare_providers hp
		JOIN users u ON u.id = hp.user_id
		WHERE ($1 = '' OR hp.verification_status = $1)
		  AND ($2 = '' OR u.role::text = $2)
		ORDER BY hp.created_at DESC
		LIMIT $3 OFFSET $4
	`, f.VerificationStatus, f.Role, f.Limit, (f.Page-1)*f.Limit)
	if err != nil {
		return nil, 0, fmt.Errorf("list providers error: %w", err)
	}
	defer rows.Close()

	items := make([]ProviderItem, 0)
	for rows.Next() {
		item, scanErr := scanProviderRow(rows)
		if scanErr != nil {
			return nil, 0, scanErr
		}
		items = append(items, item)
	}
	return items, total, rows.Err()
}

func (r *Repository) VerifyProvider(ctx context.Context, id uuid.UUID, status string, reason *string) (*ProviderItem, error) {
	query := `
		WITH updated AS (
			UPDATE healthcare_providers
			SET is_verified = ($2 = 'VERIFIED'),
			    verification_status = $2,
			    verified_at = CASE WHEN $2 = 'VERIFIED' THEN CURRENT_TIMESTAMP ELSE NULL END,
			    rejection_reason = CASE WHEN $2 = 'REJECTED' THEN $3::text ELSE NULL END,
			    updated_at = CURRENT_TIMESTAMP
			WHERE id = $1
			RETURNING id, user_id, str_number, sip_number, str_document_url, sip_document_url,
			          specialization, hourly_rate, bio, rating, total_reviews,
			          is_verified, verification_status, verified_at, rejection_reason, created_at
		)
		SELECT hp.id, hp.user_id, u.full_name, u.email, u.phone_number, u.role::text,
		       hp.str_number, hp.sip_number, hp.str_document_url, hp.sip_document_url,
		       hp.specialization, hp.hourly_rate, hp.bio, hp.rating, hp.total_reviews,
		       hp.is_verified, hp.verification_status, hp.verified_at, hp.rejection_reason, hp.created_at
		FROM updated hp
		JOIN users u ON u.id = hp.user_id
	`
	item, err := scanProviderRow(r.pool.QueryRow(ctx, query, id, status, reason))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrProviderNotFound
		}
		return nil, fmt.Errorf("verify provider error: %w", err)
	}
	return &item, nil
}

func scanProviderRow(row pgx.Row) (ProviderItem, error) {
	var it ProviderItem
	err := row.Scan(
		&it.ID, &it.UserID, &it.FullName, &it.Email, &it.PhoneNumber, &it.Role,
		&it.STRNumber, &it.SIPNumber, &it.STRDocumentURL, &it.SIPDocumentURL,
		&it.Specialization, &it.HourlyRate, &it.Bio, &it.Rating, &it.TotalReviews,
		&it.IsVerified, &it.VerificationStatus, &it.VerifiedAt, &it.RejectionReason, &it.CreatedAt,
	)
	return it, err
}
