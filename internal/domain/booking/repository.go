package booking

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/platform/identitycopy"
	"github.com/bridge-care/backend/internal/platform/ordersaga"
)

var (
	ErrBookingNotFound      = errors.New("booking not found")
	ErrProviderNotFound     = errors.New("healthcare provider not found")
	ErrServiceNotFound      = errors.New("service catalog item not found or inactive")
	ErrScheduleConflict     = errors.New("schedule conflict with confirmed provider booking")
	ErrSummaryAlreadyExists = errors.New("action summary already exists for this booking")
)

type Repository struct {
	pool *pgxpool.Pool
}

func NewRepository(pool *pgxpool.Pool) *Repository {
	return &Repository{pool: pool}
}

type OccupiedPeriod struct {
	StartTime time.Time
	EndTime   time.Time
}

type CustomerContact struct {
	FullName string
	Email    string
	Phone    string
}

func (r *Repository) ListServices(ctx context.Context) ([]ServiceCatalog, error) {
	query := `
		SELECT id, service_name, category, COALESCE(description, ''), base_rate, is_active, created_at, updated_at
		FROM service_catalogs
		WHERE is_active = true
		ORDER BY service_name ASC
	`
	rows, err := r.pool.Query(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("list services query error: %w", err)
	}
	defer rows.Close()

	services := make([]ServiceCatalog, 0)
	for rows.Next() {
		s, err := scanServiceRow(rows)
		if err != nil {
			return nil, err
		}
		services = append(services, s)
	}
	return services, rows.Err()
}

func (r *Repository) ListProviders(ctx context.Context, role string, specialization string, page int, limit int) ([]ProviderSummary, int, error) {
	var total int
	countQuery := `
		SELECT COUNT(*)
		FROM booking_providers hp
		JOIN booking_users u ON u.id = hp.user_id
		WHERE hp.is_verified = true AND u.is_active = true
		  AND ($1 = '' OR u.role::text = $1)
		  AND ($2 = '' OR hp.specialization ILIKE '%' || $2 || '%')
	`
	if err := r.pool.QueryRow(ctx, countQuery, role, specialization).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count providers error: %w", err)
	}

	query := `
		SELECT hp.id, u.role::text, u.full_name, hp.specialization, hp.str_number,
		       hp.hourly_rate, hp.bio, hp.rating, hp.total_reviews, hp.is_verified
		FROM booking_providers hp
		JOIN booking_users u ON u.id = hp.user_id
		WHERE hp.is_verified = true AND u.is_active = true
		  AND ($1 = '' OR u.role::text = $1)
		  AND ($2 = '' OR hp.specialization ILIKE '%' || $2 || '%')
		ORDER BY u.full_name ASC
		LIMIT $3 OFFSET $4
	`
	rows, err := r.pool.Query(ctx, query, role, specialization, limit, (page-1)*limit)
	if err != nil {
		return nil, 0, fmt.Errorf("list providers query error: %w", err)
	}
	defer rows.Close()

	providers := make([]ProviderSummary, 0)
	for rows.Next() {
		var p ProviderSummary
		if err := rows.Scan(
			&p.ProviderID, &p.Role, &p.FullName, &p.Specialization, &p.STRNumber,
			&p.HourlyRate, &p.Bio, &p.Rating, &p.TotalReviews, &p.IsVerified,
		); err != nil {
			return nil, 0, err
		}
		providers = append(providers, p)
	}
	return providers, total, rows.Err()
}

func (r *Repository) GetProviderByID(ctx context.Context, providerID uuid.UUID) (*ProviderSummary, error) {
	query := `
		SELECT hp.id, u.role::text, u.full_name, hp.specialization, hp.str_number,
		       hp.hourly_rate, hp.bio, hp.rating, hp.total_reviews, hp.is_verified
		FROM booking_providers hp
		JOIN booking_users u ON u.id = hp.user_id
		WHERE hp.id = $1 AND u.is_active = true
	`
	var p ProviderSummary
	err := r.pool.QueryRow(ctx, query, providerID).Scan(
		&p.ProviderID, &p.Role, &p.FullName, &p.Specialization, &p.STRNumber,
		&p.HourlyRate, &p.Bio, &p.Rating, &p.TotalReviews, &p.IsVerified,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrProviderNotFound
		}
		return nil, fmt.Errorf("get provider by id error: %w", err)
	}
	return &p, nil
}

func (r *Repository) ResolveHourlyRate(ctx context.Context, providerID uuid.UUID, serviceID *uuid.UUID, fallback decimal.Decimal) (decimal.Decimal, error) {
	if serviceID == nil {
		return fallback, nil
	}
	var exists bool
	if err := r.pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM service_catalogs WHERE id = $1 AND is_active = true)", *serviceID).Scan(&exists); err != nil {
		return decimal.Zero, fmt.Errorf("check service catalog error: %w", err)
	}
	if !exists {
		return decimal.Zero, ErrServiceNotFound
	}
	query := `
		SELECT COALESCE(ps.custom_rate, sc.base_rate)
		FROM service_catalogs sc
		INNER JOIN provider_services ps
			ON ps.service_id = sc.id AND ps.provider_id = $1
		WHERE sc.id = $2 AND sc.is_active = true
	`
	var rate decimal.Decimal
	if err := r.pool.QueryRow(ctx, query, providerID, *serviceID).Scan(&rate); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return decimal.Zero, fmt.Errorf("%w: selected service is not offered by this provider", ErrValidation)
		}
		return decimal.Zero, fmt.Errorf("resolve hourly rate error: %w", err)
	}
	return rate, nil
}

func (r *Repository) CountPendingBookingsByPatient(ctx context.Context, patientID uuid.UUID) (int, error) {
	var count int
	if err := r.pool.QueryRow(
		ctx,
		"SELECT COUNT(*) FROM home_care_bookings WHERE patient_id = $1 AND status = 'PENDING_PAYMENT'",
		patientID,
	).Scan(&count); err != nil {
		return 0, fmt.Errorf("count pending bookings error: %w", err)
	}
	return count, nil
}

func (r *Repository) GetCustomerContact(ctx context.Context, userID uuid.UUID) (CustomerContact, error) {
	var c CustomerContact
	err := identitycopy.WaitForRow(ctx, r.pool, `SELECT full_name, email, phone_number FROM booking_users WHERE id = $1`, []any{userID}, &c.FullName, &c.Email, &c.Phone)
	if err != nil {
		return CustomerContact{}, fmt.Errorf("get customer contact error: %w", err)
	}
	return c, nil
}

func (r *Repository) CreateBookingTx(ctx context.Context, b *HomeCareBooking) error {
	const identityQuery = `SELECT 1 FROM booking_users u CROSS JOIN booking_providers p WHERE u.id=$1 AND p.id=$2`
	if err := identitycopy.WaitForMatch(ctx, r.pool, identityQuery, b.PatientID, b.HealthcareProviderID); err != nil {
		return err
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin booking tx error: %w", err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	if err := identitycopy.RequireRow(ctx, tx, identityQuery+` FOR KEY SHARE OF u,p`, b.PatientID, b.HealthcareProviderID); err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtext($1::text))", b.HealthcareProviderID.String()); err != nil {
		return fmt.Errorf("acquire provider booking lock error: %w", err)
	}

	var overlap bool
	overlapQuery := `
		SELECT EXISTS (
			SELECT 1 FROM home_care_bookings
			WHERE healthcare_provider_id = $1
			  AND status IN ('PENDING_PAYMENT', 'CONFIRMED', 'IN_TRANSIT', 'IN_SERVICE', 'COMPLETED')
			  AND booking_period && tstzrange($2, $3, '[)')
		)
	`
	if err := tx.QueryRow(ctx, overlapQuery, b.HealthcareProviderID, b.StartTime, b.EndTime).Scan(&overlap); err != nil {
		return fmt.Errorf("check db booking overlap error: %w", err)
	}
	if overlap {
		return ErrSlotAlreadyLocked
	}

	insertQuery := `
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
	if _, err := tx.Exec(
		ctx, insertQuery,
		b.ID, b.BookingCode, b.PatientID, b.HealthcareProviderID, b.ServiceID,
		b.StartTime, b.EndTime, b.ServiceAddress, b.ServiceLatitude, b.ServiceLongitude,
		b.BasePrice, b.TotalPrice, b.Status, b.CreatedAt, b.UpdatedAt,
	); err != nil {
		return fmt.Errorf("insert booking error: %w", err)
	}
	if err := ordersaga.Booking.AppendAudited(ctx, tx, b.ID, audit.Entry{UserID: &b.PatientID, UserRole: "PATIENT", Action: "BOOKING_CREATED", EntityType: "HOME_CARE_BOOKING", EntityID: b.ID.String(), Changes: map[string]any{"order_id": "ORDER-" + b.BookingCode, "total_price": b.TotalPrice}}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *Repository) GetOccupiedPeriods(ctx context.Context, providerID uuid.UUID, dayStart time.Time, dayEnd time.Time) ([]OccupiedPeriod, error) {
	query := `
		SELECT lower(booking_period), upper(booking_period)
		FROM home_care_bookings
		WHERE healthcare_provider_id = $1
		  AND status IN ('PENDING_PAYMENT', 'CONFIRMED', 'IN_TRANSIT', 'IN_SERVICE', 'COMPLETED')
		  AND booking_period && tstzrange($2, $3, '[)')
	`
	rows, err := r.pool.Query(ctx, query, providerID, dayStart, dayEnd)
	if err != nil {
		return nil, fmt.Errorf("get occupied periods error: %w", err)
	}
	defer rows.Close()

	var periods []OccupiedPeriod
	for rows.Next() {
		var p OccupiedPeriod
		if err := rows.Scan(&p.StartTime, &p.EndTime); err != nil {
			return nil, err
		}
		periods = append(periods, p)
	}
	return periods, rows.Err()
}

func (r *Repository) GetBookingByID(ctx context.Context, id uuid.UUID) (*HomeCareBooking, error) {
	query := `
		SELECT b.id, b.booking_code, b.patient_id, b.healthcare_provider_id, b.service_id,
		       lower(b.booking_period), upper(b.booking_period),
		       b.service_address, b.service_latitude, b.service_longitude,
		       b.base_price, b.total_price, b.status::text, b.created_at, b.updated_at,
		       hp.id, u.full_name, u.phone_number
		FROM home_care_bookings b
		JOIN booking_providers hp ON hp.id = b.healthcare_provider_id
		JOIN booking_users u ON u.id = hp.user_id
		WHERE b.id = $1
	`
	var b HomeCareBooking
	var prov BookingProviderInfo
	err := r.pool.QueryRow(ctx, query, id).Scan(
		&b.ID, &b.BookingCode, &b.PatientID, &b.HealthcareProviderID, &b.ServiceID,
		&b.StartTime, &b.EndTime, &b.ServiceAddress, &b.ServiceLatitude, &b.ServiceLongitude,
		&b.BasePrice, &b.TotalPrice, &b.Status, &b.CreatedAt, &b.UpdatedAt,
		&prov.ID, &prov.Name, &prov.Phone,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrBookingNotFound
		}
		return nil, fmt.Errorf("get booking by id error: %w", err)
	}
	b.Provider = &prov
	b.ActionSummary, err = r.getActionSummaryByBookingID(ctx, id)
	if err != nil {
		return nil, err
	}
	return &b, nil
}

func (r *Repository) getActionSummaryByBookingID(ctx context.Context, bookingID uuid.UUID) (*ActionSummary, error) {
	query := `
		SELECT id, booking_id, healthcare_provider_id, blood_pressure, heart_rate_bpm,
		       temperature_celsius, oxygen_saturation, clinical_notes, recommendations,
		       recorded_at, created_at, updated_at
		FROM home_care_action_summaries
		WHERE booking_id = $1
	`
	var s ActionSummary
	err := r.pool.QueryRow(ctx, query, bookingID).Scan(
		&s.ID, &s.BookingID, &s.HealthcareProviderID, &s.BloodPressure, &s.HeartRateBPM,
		&s.TemperatureCelsius, &s.OxygenSaturation, &s.ClinicalNotes, &s.Recommendations,
		&s.RecordedAt, &s.CreatedAt, &s.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get action summary error: %w", err)
	}
	return &s, nil
}

func (r *Repository) ListBookings(ctx context.Context, f BookingListFilter) ([]HomeCareBooking, int, error) {
	countQuery := `
		SELECT COUNT(*)
		FROM home_care_bookings
		WHERE ($1::uuid IS NULL OR patient_id = $1)
		  AND ($2::uuid IS NULL OR healthcare_provider_id = $2)
		  AND ($3 = '' OR status::text = $3)
	`
	var total int
	if err := r.pool.QueryRow(ctx, countQuery, f.PatientID, f.ProviderID, f.Status).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count bookings error: %w", err)
	}

	query := `
		SELECT id, booking_code, patient_id, healthcare_provider_id, service_id,
		       lower(booking_period), upper(booking_period),
		       service_address, service_latitude, service_longitude,
		       base_price, total_price, status::text, created_at, updated_at
		FROM home_care_bookings
		WHERE ($1::uuid IS NULL OR patient_id = $1)
		  AND ($2::uuid IS NULL OR healthcare_provider_id = $2)
		  AND ($3 = '' OR status::text = $3)
		ORDER BY created_at DESC
		LIMIT $4 OFFSET $5
	`
	rows, err := r.pool.Query(ctx, query, f.PatientID, f.ProviderID, f.Status, f.Limit, (f.Page-1)*f.Limit)
	if err != nil {
		return nil, 0, fmt.Errorf("list bookings error: %w", err)
	}
	defer rows.Close()

	list := make([]HomeCareBooking, 0)
	for rows.Next() {
		var b HomeCareBooking
		if err := rows.Scan(
			&b.ID, &b.BookingCode, &b.PatientID, &b.HealthcareProviderID, &b.ServiceID,
			&b.StartTime, &b.EndTime, &b.ServiceAddress, &b.ServiceLatitude, &b.ServiceLongitude,
			&b.BasePrice, &b.TotalPrice, &b.Status, &b.CreatedAt, &b.UpdatedAt,
		); err != nil {
			return nil, 0, err
		}
		list = append(list, b)
	}
	return list, total, rows.Err()
}

func (r *Repository) UpdateBookingStatusConditional(ctx context.Context, id uuid.UUID, expectedCurrent string, next string, actor audit.Actor) error {
	query := `
		UPDATE home_care_bookings
		SET status = $1::booking_status_enum, updated_at = CURRENT_TIMESTAMP,
		    refund_reason = CASE WHEN $1::booking_status_enum = 'REQUIRES_REFUND' THEN 'ORDER_CANCELLED' ELSE refund_reason END
		WHERE id = $2 AND status = $3::booking_status_enum
	`
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		changed, err := ordersaga.Booking.Exec(ctx, tx, id, query, next, id, expectedCurrent)
		if err != nil {
			return fmt.Errorf("change booking status: %w", err)
		}
		if !changed {
			return ErrInvalidTransition
		}
		return audit.Append(ctx, tx, "booking", actor.Entry("BOOKING_STATUS_MUTATED", "HOME_CARE_BOOKING", id.String(), map[string]any{"from": expectedCurrent, "to": next}))
	})
}

func (r *Repository) CreateActionSummary(ctx context.Context, s *ActionSummary) error {
	const identityQuery = `SELECT 1 FROM booking_providers WHERE id=$1`
	if err := identitycopy.WaitForMatch(ctx, r.pool, identityQuery, s.HealthcareProviderID); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		if err := identitycopy.RequireRow(ctx, tx, identityQuery+` FOR KEY SHARE`, s.HealthcareProviderID); err != nil {
			return err
		}
		query := `
		INSERT INTO home_care_action_summaries (
			id, booking_id, healthcare_provider_id, blood_pressure, heart_rate_bpm,
			temperature_celsius, oxygen_saturation, clinical_notes, recommendations,
			recorded_at, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $11)
	`
		_, err := tx.Exec(
			ctx, query,
			s.ID, s.BookingID, s.HealthcareProviderID, s.BloodPressure, s.HeartRateBPM,
			s.TemperatureCelsius, s.OxygenSaturation, s.ClinicalNotes, s.Recommendations,
			s.RecordedAt, s.CreatedAt,
		)
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return ErrSummaryAlreadyExists
			}
			return fmt.Errorf("insert action summary error: %w", err)
		}
		return nil
	})
}
