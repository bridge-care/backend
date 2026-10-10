package booking

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrBookingNotFound  = errors.New("booking not found")
	ErrProviderNotFound = errors.New("healthcare provider not found")
	ErrScheduleConflict = errors.New("schedule conflict with confirmed provider booking")
)

type Repository interface {
	ListServices(ctx context.Context) ([]ServiceCatalog, error)
	ListProviders(ctx context.Context, specialization string) ([]ProviderSummary, error)
	GetProviderByID(ctx context.Context, providerID uuid.UUID) (*ProviderSummary, error)
	CreateBooking(ctx context.Context, booking *HomeCareBooking) error
	GetBookingByID(ctx context.Context, id uuid.UUID) (*HomeCareBooking, error)
	ListBookingsByPatient(ctx context.Context, patientID uuid.UUID) ([]HomeCareBooking, error)
	UpdateBookingStatus(ctx context.Context, id uuid.UUID, status string) error
}

type postgresRepository struct {
	pool *pgxpool.Pool
}

func NewRepository(pool *pgxpool.Pool) Repository {
	return &postgresRepository{pool: pool}
}

func (r *postgresRepository) ListServices(ctx context.Context) ([]ServiceCatalog, error) {
	query := `
		SELECT id, service_name, category, description, base_rate, is_active, created_at, updated_at
		FROM service_catalogs
		WHERE is_active = true
		ORDER BY service_name ASC
	`
	rows, err := r.pool.Query(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("list services query error: %w", err)
	}
	defer rows.Close()

	var services []ServiceCatalog
	for rows.Next() {
		var s ServiceCatalog
		if err := rows.Scan(&s.ID, &s.ServiceName, &s.Category, &s.Description, &s.BaseRate, &s.IsActive, &s.CreatedAt, &s.UpdatedAt); err != nil {
			return nil, err
		}
		services = append(services, s)
	}
	return services, nil
}

func (r *postgresRepository) ListProviders(ctx context.Context, specialization string) ([]ProviderSummary, error) {
	query := `
		SELECT hp.id, u.full_name, hp.specialization, hp.str_number, hp.hourly_rate, hp.is_verified
		FROM healthcare_providers hp
		JOIN users u ON u.id = hp.user_id
		WHERE hp.is_verified = true
	`
	var args []any
	if specialization != "" {
		query += " AND hp.specialization ILIKE $1"
		args = append(args, "%"+specialization+"%")
	}
	query += " ORDER BY u.full_name ASC"

	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list providers query error: %w", err)
	}
	defer rows.Close()

	var providers []ProviderSummary
	for rows.Next() {
		var p ProviderSummary
		if err := rows.Scan(&p.ProviderID, &p.FullName, &p.Specialization, &p.STRNumber, &p.HourlyRate, &p.IsVerified); err != nil {
			return nil, err
		}
		providers = append(providers, p)
	}
	return providers, nil
}

func (r *postgresRepository) GetProviderByID(ctx context.Context, providerID uuid.UUID) (*ProviderSummary, error) {
	query := `
		SELECT hp.id, u.full_name, hp.specialization, hp.str_number, hp.hourly_rate, hp.is_verified
		FROM healthcare_providers hp
		JOIN users u ON u.id = hp.user_id
		WHERE hp.id = $1
	`
	row := r.pool.QueryRow(ctx, query, providerID)
	var p ProviderSummary
	if err := row.Scan(&p.ProviderID, &p.FullName, &p.Specialization, &p.STRNumber, &p.HourlyRate, &p.IsVerified); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrProviderNotFound
		}
		return nil, fmt.Errorf("get provider by id error: %w", err)
	}
	return &p, nil
}

func (r *postgresRepository) CreateBooking(ctx context.Context, b *HomeCareBooking) error {
	query := `
		INSERT INTO home_care_bookings (
			id, booking_code, patient_id, healthcare_provider_id, service_id,
			booking_period, service_address, service_latitude, service_longitude,
			base_price, total_price, status, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5,
			tstzrange($6, $7, '[)'), $8, $9, $10,
			$11, $12, $13, $14, $15
		)
	`
	_, err := r.pool.Exec(ctx, query,
		b.ID,
		b.BookingCode,
		b.PatientID,
		b.HealthcareProviderID,
		b.ServiceID,
		b.StartTime,
		b.EndTime,
		b.ServiceAddress,
		b.ServiceLatitude,
		b.ServiceLongitude,
		b.BasePrice,
		b.TotalPrice,
		b.Status,
		b.CreatedAt,
		b.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("create booking error: %w", err)
	}
	return nil
}

func (r *postgresRepository) GetBookingByID(ctx context.Context, id uuid.UUID) (*HomeCareBooking, error) {
	query := `
		SELECT id, booking_code, patient_id, healthcare_provider_id, service_id,
		       lower(booking_period), upper(booking_period),
		       service_address, service_latitude, service_longitude,
		       base_price, total_price, status, created_at, updated_at
		FROM home_care_bookings
		WHERE id = $1
	`
	row := r.pool.QueryRow(ctx, query, id)
	var b HomeCareBooking
	err := row.Scan(
		&b.ID,
		&b.BookingCode,
		&b.PatientID,
		&b.HealthcareProviderID,
		&b.ServiceID,
		&b.StartTime,
		&b.EndTime,
		&b.ServiceAddress,
		&b.ServiceLatitude,
		&b.ServiceLongitude,
		&b.BasePrice,
		&b.TotalPrice,
		&b.Status,
		&b.CreatedAt,
		&b.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrBookingNotFound
		}
		return nil, fmt.Errorf("get booking by id error: %w", err)
	}
	return &b, nil
}

func (r *postgresRepository) ListBookingsByPatient(ctx context.Context, patientID uuid.UUID) ([]HomeCareBooking, error) {
	query := `
		SELECT id, booking_code, patient_id, healthcare_provider_id, service_id,
		       lower(booking_period), upper(booking_period),
		       service_address, service_latitude, service_longitude,
		       base_price, total_price, status, created_at, updated_at
		FROM home_care_bookings
		WHERE patient_id = $1
		ORDER BY created_at DESC
	`
	rows, err := r.pool.Query(ctx, query, patientID)
	if err != nil {
		return nil, fmt.Errorf("list bookings by patient error: %w", err)
	}
	defer rows.Close()

	var list []HomeCareBooking
	for rows.Next() {
		var b HomeCareBooking
		if err := rows.Scan(
			&b.ID,
			&b.BookingCode,
			&b.PatientID,
			&b.HealthcareProviderID,
			&b.ServiceID,
			&b.StartTime,
			&b.EndTime,
			&b.ServiceAddress,
			&b.ServiceLatitude,
			&b.ServiceLongitude,
			&b.BasePrice,
			&b.TotalPrice,
			&b.Status,
			&b.CreatedAt,
			&b.UpdatedAt,
		); err != nil {
			return nil, err
		}
		list = append(list, b)
	}
	return list, nil
}

func (r *postgresRepository) UpdateBookingStatus(ctx context.Context, id uuid.UUID, status string) error {
	query := `
		UPDATE home_care_bookings
		SET status = $1, updated_at = CURRENT_TIMESTAMP
		WHERE id = $2
	`
	_, err := r.pool.Exec(ctx, query, status, id)
	if err != nil {
		return fmt.Errorf("update booking status error: %w", err)
	}
	return nil
}
