package booking

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/bridge-care/backend/internal/platform/database"
)

func (r *Repository) ListAdminServices(ctx context.Context) ([]ServiceCatalog, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, service_name, category, COALESCE(description, ''), base_rate, is_active, created_at, updated_at
		FROM service_catalogs
		ORDER BY category ASC, service_name ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("list service catalogs error: %w", err)
	}
	defer rows.Close()

	items := make([]ServiceCatalog, 0)
	for rows.Next() {
		item, scanErr := scanServiceRow(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (r *Repository) CreateService(ctx context.Context, req *UpsertServiceRequest) (*ServiceCatalog, error) {
	active := true
	if req.IsActive != nil {
		active = *req.IsActive
	}
	row := r.pool.QueryRow(ctx, `
		INSERT INTO service_catalogs (service_name, category, description, base_rate, is_active)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id, service_name, category, COALESCE(description, ''), base_rate, is_active, created_at, updated_at
	`, req.ServiceName, req.Category, req.Description, req.BaseRate, active)

	item, err := scanServiceRow(row)
	if err != nil {
		if database.ErrorCode(err) == "23505" {
			return nil, ErrServiceConflict
		}
		return nil, fmt.Errorf("create service catalog error: %w", err)
	}
	return &item, nil
}

func (r *Repository) UpdateService(ctx context.Context, id uuid.UUID, req *UpsertServiceRequest) (*ServiceCatalog, error) {
	row := r.pool.QueryRow(ctx, `
		UPDATE service_catalogs
		SET service_name = $2,
		    category = $3,
		    description = $4,
		    base_rate = $5,
		    is_active = COALESCE($6::boolean, is_active),
		    updated_at = CURRENT_TIMESTAMP
		WHERE id = $1
		RETURNING id, service_name, category, COALESCE(description, ''), base_rate, is_active, created_at, updated_at
	`, id, req.ServiceName, req.Category, req.Description, req.BaseRate, req.IsActive)

	item, err := scanServiceRow(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, errAdminServiceNotFound
		}
		if database.ErrorCode(err) == "23505" {
			return nil, ErrServiceConflict
		}
		return nil, fmt.Errorf("update service catalog error: %w", err)
	}
	return &item, nil
}

func (r *Repository) DeactivateService(ctx context.Context, id uuid.UUID) (*ServiceCatalog, error) {
	row := r.pool.QueryRow(ctx, `
		UPDATE service_catalogs
		SET is_active = FALSE, updated_at = CURRENT_TIMESTAMP
		WHERE id = $1
		RETURNING id, service_name, category, COALESCE(description, ''), base_rate, is_active, created_at, updated_at
	`, id)

	item, err := scanServiceRow(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, errAdminServiceNotFound
		}
		return nil, fmt.Errorf("deactivate service catalog error: %w", err)
	}
	return &item, nil
}

func scanServiceRow(row pgx.Row) (ServiceCatalog, error) {
	var it ServiceCatalog
	err := row.Scan(
		&it.ID, &it.ServiceName, &it.Category, &it.Description,
		&it.BaseRate, &it.IsActive, &it.CreatedAt, &it.UpdatedAt,
	)
	return it, err
}
