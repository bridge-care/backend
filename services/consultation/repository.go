package consultation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/platform/authz"
	"github.com/bridge-care/backend/internal/platform/identitycopy"
	"github.com/bridge-care/backend/internal/platform/ordersaga"
)

var (
	ErrConsultationNotFound = errors.New("consultation not found")
	ErrDoctorNotFound       = errors.New("doctor provider not found")
	ErrDoctorUnavailable    = errors.New("doctor has no active schedule at requested time")
	ErrQuotaExceeded        = errors.New("doctor consultation quota exceeded for selected window")
	ErrInvalidSessionState  = errors.New("consultation is not in a valid state for this operation")
	ErrMessageConflict      = errors.New("consultation message ID conflict")
)

type Repository struct {
	pool *pgxpool.Pool
}

func NewRepository(pool *pgxpool.Pool) *Repository {
	return &Repository{pool: pool}
}

func (r *Repository) GetDoctorProvider(ctx context.Context, doctorID uuid.UUID) (*DoctorProviderInfo, error) {
	query := `
		SELECT hp.id, hp.user_id, u.full_name, hp.hourly_rate, hp.is_verified
		FROM consultation_providers hp
		JOIN consultation_users u ON u.id = hp.user_id
		WHERE hp.id = $1 AND u.role = 'DOCTOR' AND u.is_active = TRUE
	`
	var info DoctorProviderInfo
	err := r.pool.QueryRow(ctx, query, doctorID).Scan(
		&info.ProviderID, &info.UserID, &info.FullName, &info.HourlyRate, &info.IsVerified,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrDoctorNotFound
		}
		return nil, fmt.Errorf("get doctor provider error: %w", err)
	}
	return &info, nil
}

func (r *Repository) GetCustomerContact(ctx context.Context, userID uuid.UUID) (*CustomerContact, error) {
	var c CustomerContact
	err := identitycopy.WaitForRow(ctx, r.pool, `SELECT full_name, email, phone_number FROM consultation_users WHERE id = $1`, []any{userID}, &c.FullName, &c.Email, &c.Phone)
	if err != nil {
		return nil, fmt.Errorf("get customer contact error: %w", err)
	}
	return &c, nil
}

func (r *Repository) ListDoctorSchedules(ctx context.Context, doctorID uuid.UUID, targetDate time.Time) ([]DoctorSchedule, error) {
	var exists bool
	err := r.pool.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM consultation_providers hp
			JOIN consultation_users u ON u.id = hp.user_id
			WHERE hp.id = $1 AND u.role = 'DOCTOR'
		)`, doctorID).Scan(&exists)
	if err != nil {
		return nil, fmt.Errorf("check doctor exists error: %w", err)
	}
	if !exists {
		return nil, ErrDoctorNotFound
	}

	rows, err := r.pool.Query(ctx, `
		SELECT id, doctor_id, day_of_week, start_time::text, end_time::text, max_quota, is_active
		FROM doctor_schedules
		WHERE doctor_id = $1
		ORDER BY day_of_week ASC, start_time ASC
	`, doctorID)
	if err != nil {
		return nil, fmt.Errorf("list doctor schedules error: %w", err)
	}
	defer rows.Close()

	list := make([]DoctorSchedule, 0)
	for rows.Next() {
		var s DoctorSchedule
		if scanErr := rows.Scan(&s.ID, &s.DoctorID, &s.DayOfWeek, &s.StartTime, &s.EndTime, &s.MaxQuota, &s.IsActive); scanErr != nil {
			return nil, scanErr
		}
		s.RemainingQuota = s.MaxQuota
		list = append(list, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	targetDay := int(targetDate.In(jakartaZone).Weekday())
	for i := range list {
		if !list[i].IsActive || list[i].DayOfWeek != targetDay {
			continue
		}
		winStart, winEnd, boundErr := WindowUTCBounds(targetDate, list[i].StartTime, list[i].EndTime)
		if boundErr != nil {
			continue
		}
		booked, countErr := r.countWindowBookings(ctx, r.pool, doctorID, winStart, winEnd)
		if countErr != nil {
			return nil, countErr
		}
		list[i].BookedCount = booked
		if list[i].MaxQuota > booked {
			list[i].RemainingQuota = list[i].MaxQuota - booked
		} else {
			list[i].RemainingQuota = 0
		}
	}
	return list, nil
}

func (r *Repository) ReplaceDoctorSchedulesTx(ctx context.Context, doctorID uuid.UUID, items []UpsertScheduleItem, actor audit.Actor) ([]DoctorSchedule, error) {
	const identityQuery = `SELECT 1 FROM consultation_providers WHERE id=$1`
	if err := identitycopy.WaitForMatch(ctx, r.pool, identityQuery, doctorID); err != nil {
		return nil, err
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin schedule tx error: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := identitycopy.RequireRow(ctx, tx, identityQuery+` FOR KEY SHARE`, doctorID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, "DELETE FROM doctor_schedules WHERE doctor_id = $1", doctorID); err != nil {
		return nil, fmt.Errorf("clear doctor schedules error: %w", err)
	}

	insertSQL := `
		INSERT INTO doctor_schedules (id, doctor_id, day_of_week, start_time, end_time, max_quota, is_active)
		VALUES ($1, $2, $3, $4::time, $5::time, $6, $7)
		RETURNING id, doctor_id, day_of_week, start_time::text, end_time::text, max_quota, is_active
	`
	out := make([]DoctorSchedule, 0, len(items))
	for _, item := range items {
		var s DoctorSchedule
		if err := tx.QueryRow(
			ctx, insertSQL,
			uuid.New(), doctorID, item.DayOfWeek, item.StartTime, item.EndTime, item.MaxQuota, item.IsActive,
		).Scan(&s.ID, &s.DoctorID, &s.DayOfWeek, &s.StartTime, &s.EndTime, &s.MaxQuota, &s.IsActive); err != nil {
			return nil, fmt.Errorf("insert doctor schedule error: %w", err)
		}
		s.RemainingQuota = s.MaxQuota
		out = append(out, s)
	}
	if err := audit.Append(ctx, tx, "consultation", actor.Entry("DOCTOR_SCHEDULE_SAVED", "DOCTOR_SCHEDULE", doctorID.String(), map[string]any{"windows": len(out)})); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit schedule tx error: %w", err)
	}
	return out, nil
}

func (r *Repository) CreateConsultationWithQuotaTx(ctx context.Context, c *Consultation, lockKey int64, targetJakarta time.Time) error {
	const identityQuery = `SELECT 1 FROM consultation_users u CROSS JOIN consultation_providers p WHERE u.id=$1 AND p.id=$2`
	if err := identitycopy.WaitForMatch(ctx, r.pool, identityQuery, c.PatientID, c.DoctorID); err != nil {
		return err
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin consultation tx error: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := identitycopy.RequireRow(ctx, tx, identityQuery+` FOR KEY SHARE OF u,p`, c.PatientID, c.DoctorID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", lockKey); err != nil {
		return fmt.Errorf("acquire quota lock error: %w", err)
	}

	dayOfWeek := int(targetJakarta.Weekday())
	localClock := targetJakarta.Format("15:04:05")
	var startClock, endClock string
	var maxQuota int
	err = tx.QueryRow(ctx, `
		SELECT start_time::text, end_time::text, max_quota
		FROM doctor_schedules
		WHERE doctor_id = $1
		  AND day_of_week = $2
		  AND is_active = TRUE
		  AND start_time <= $3::time
		  AND end_time > $3::time
		ORDER BY start_time ASC
		LIMIT 1
		FOR SHARE
	`, c.DoctorID, dayOfWeek, localClock).Scan(&startClock, &endClock, &maxQuota)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrDoctorUnavailable
		}
		return fmt.Errorf("query doctor schedule window error: %w", err)
	}

	winStart, winEnd, err := WindowUTCBounds(targetJakarta, startClock, endClock)
	if err != nil {
		return err
	}
	booked, err := r.countWindowBookings(ctx, tx, c.DoctorID, winStart, winEnd)
	if err != nil {
		return err
	}
	if booked >= maxQuota {
		return ErrQuotaExceeded
	}

	if err := insertConsultationTx(ctx, tx, c); err != nil {
		return err
	}
	if err := ordersaga.Consultation.AppendAudited(ctx, tx, c.ID, audit.Entry{UserID: &c.PatientID, UserRole: "PATIENT", Action: "CONSULTATION_CREATED", EntityType: "CONSULTATION", EntityID: c.ID.String(), Changes: map[string]any{"order_id": "ORDER-" + c.ConsultationCode, "price": c.Price}}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

type queryRower interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func (r *Repository) countWindowBookings(ctx context.Context, q queryRower, doctorID uuid.UUID, startUTC, endUTC time.Time) (int, error) {
	var count int
	err := q.QueryRow(ctx, `
		SELECT COUNT(*)
		FROM consultations
		WHERE doctor_id = $1
		  AND COALESCE(scheduled_start, created_at) >= $2
		  AND COALESCE(scheduled_start, created_at) < $3
		  AND status NOT IN ('CANCELLED', 'EXPIRED', 'REFUNDED')
	`, doctorID, startUTC, endUTC).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count consultation quota error: %w", err)
	}
	return count, nil
}

func insertConsultationTx(ctx context.Context, tx pgx.Tx, c *Consultation) error {
	query := `
		INSERT INTO consultations (
			id, consultation_code, patient_id, doctor_id, scheduled_start,
			max_duration_seconds, price, status, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8::consultation_status_enum, $9, $10
		)
	`
	_, err := tx.Exec(ctx, query,
		c.ID, c.ConsultationCode, c.PatientID, c.DoctorID, c.ScheduledStart,
		c.MaxDurationSeconds, c.Price, c.Status, c.CreatedAt, c.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert consultation error: %w", err)
	}
	return nil
}

func (r *Repository) GetConsultationByID(ctx context.Context, id uuid.UUID) (*Consultation, error) {
	query := `
		SELECT c.id, c.consultation_code, c.patient_id, c.doctor_id,
		       du.full_name, pu.full_name,
		       c.scheduled_start, c.actual_started_at, c.actual_ended_at,
		       c.max_duration_seconds, c.price, c.status::text,
		       c.medical_summary, c.prescription_data, c.created_at, c.updated_at
		FROM consultations c
		LEFT JOIN consultation_providers hp ON hp.id = c.doctor_id
		LEFT JOIN consultation_users du ON du.id = hp.user_id
		LEFT JOIN consultation_users pu ON pu.id = c.patient_id
		WHERE c.id = $1
	`
	return scanConsultationRow(r.pool.QueryRow(ctx, query, id))
}

func (r *Repository) GetConsultationStatus(ctx context.Context, id uuid.UUID) (string, error) {
	var status string
	if err := r.pool.QueryRow(ctx, "SELECT status::text FROM consultations WHERE id = $1", id).Scan(&status); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", ErrConsultationNotFound
		}
		return "", fmt.Errorf("get consultation status error: %w", err)
	}
	return status, nil
}

func scanConsultationRow(row pgx.Row) (*Consultation, error) {
	var c Consultation
	var prescRaw []byte
	err := row.Scan(
		&c.ID, &c.ConsultationCode, &c.PatientID, &c.DoctorID,
		&c.DoctorName, &c.PatientName,
		&c.ScheduledStart, &c.ActualStartedAt, &c.ActualEndedAt,
		&c.MaxDurationSeconds, &c.Price, &c.Status,
		&c.MedicalSummary, &prescRaw, &c.CreatedAt, &c.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrConsultationNotFound
		}
		return nil, fmt.Errorf("scan consultation error: %w", err)
	}
	if len(prescRaw) > 0 {
		_ = json.Unmarshal(prescRaw, &c.PrescriptionData)
	}
	return &c, nil
}

func (r *Repository) StartConsultationSession(ctx context.Context, id uuid.UUID) (*time.Time, int, error) {
	query := `
		UPDATE consultations
		SET status = 'ACTIVE',
		    actual_started_at = COALESCE(actual_started_at, CURRENT_TIMESTAMP),
		    updated_at = CURRENT_TIMESTAMP
		WHERE id = $1 AND status = 'PAID_WAITING_DOCTOR'
		RETURNING actual_started_at, max_duration_seconds
	`
	var startedAt time.Time
	var maxDuration int
	err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, query, id).Scan(&startedAt, &maxDuration); err != nil {
			return err
		}
		return ordersaga.Consultation.AppendAudited(ctx, tx, id, audit.Entry{UserRole: "SYSTEM", Action: "CONSULTATION_ENGAGED", EntityType: "CONSULTATION", EntityID: id.String(), Changes: map[string]any{"max_duration_seconds": maxDuration}})
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, 0, nil
		}
		return nil, 0, fmt.Errorf("start consultation session error: %w", err)
	}
	return &startedAt, maxDuration, nil
}

func (r *Repository) EndConsultationEarly(ctx context.Context, id uuid.UUID, actor audit.Actor) (time.Time, error) {
	query := `
		UPDATE consultations
		SET status = 'CONSULTATION_ENDED',
		    actual_ended_at = CURRENT_TIMESTAMP,
		    updated_at = CURRENT_TIMESTAMP
		WHERE id = $1 AND status = 'ACTIVE'
		RETURNING actual_ended_at
	`
	var endedAt time.Time
	err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, query, id).Scan(&endedAt); err != nil {
			return err
		}
		return ordersaga.Consultation.AppendAudited(ctx, tx, id, actor.Entry("CONSULTATION_ENDED", "CONSULTATION", id.String(), nil))
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return time.Time{}, ErrInvalidSessionState
		}
		return time.Time{}, fmt.Errorf("end consultation early error: %w", err)
	}
	return endedAt, nil
}

func (r *Repository) CancelPendingConsultation(ctx context.Context, id uuid.UUID) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		changed, err := ordersaga.Consultation.Exec(ctx, tx, id, `
			UPDATE consultations SET status = 'CANCELLED', updated_at = CURRENT_TIMESTAMP
			WHERE id = $1 AND status = 'PENDING_PAYMENT'
		`, id)
		if err != nil || !changed {
			return err
		}
		return audit.Append(ctx, tx, "consultation", audit.Entry{UserRole: "SYSTEM", Action: "CONSULTATION_CANCELLED", EntityType: "CONSULTATION", EntityID: id.String()})
	})
}

func (r *Repository) ListConsultationsBySubject(ctx context.Context, sub authz.Subject) ([]Consultation, error) {
	base := `
		SELECT c.id, c.consultation_code, c.patient_id, c.doctor_id,
		       du.full_name, pu.full_name,
		       c.scheduled_start, c.actual_started_at, c.actual_ended_at,
		       c.max_duration_seconds, c.price, c.status::text,
		       c.medical_summary, c.prescription_data, c.created_at, c.updated_at
		FROM consultations c
		LEFT JOIN consultation_providers hp ON hp.id = c.doctor_id
		LEFT JOIN consultation_users du ON du.id = hp.user_id
		LEFT JOIN consultation_users pu ON pu.id = c.patient_id
	`
	var rows pgx.Rows
	var err error
	switch sub.Role {
	case "DOCTOR":
		if sub.ProviderID == nil {
			return []Consultation{}, nil
		}
		rows, err = r.pool.Query(ctx, base+" WHERE c.doctor_id = $1 ORDER BY c.created_at DESC", *sub.ProviderID)
	case "ADMIN":
		rows, err = r.pool.Query(ctx, base+" ORDER BY c.created_at DESC")
	default:
		rows, err = r.pool.Query(ctx, base+" WHERE c.patient_id = $1 ORDER BY c.created_at DESC", sub.UserID)
	}
	if err != nil {
		return nil, fmt.Errorf("list consultations error: %w", err)
	}
	defer rows.Close()

	list := make([]Consultation, 0)
	for rows.Next() {
		item, scanErr := scanConsultationRow(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		list = append(list, *item)
	}
	return list, rows.Err()
}

func (r *Repository) SaveMessage(ctx context.Context, msg *Message) error {
	const identityQuery = `SELECT 1 FROM consultation_users WHERE id=$1`
	if err := identitycopy.WaitForMatch(ctx, r.pool, identityQuery, msg.SenderID); err != nil {
		return err
	}
	var payloadBytes []byte
	if msg.Payload != nil {
		payloadBytes, _ = json.Marshal(msg.Payload)
	}
	query := `
		INSERT INTO consultation_messages (id, consultation_id, sender_id, message_type, content, payload, sent_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (id) DO NOTHING
	`
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		if err := lockMessageConsultation(ctx, tx, msg.ConsultationID); err != nil {
			return err
		}
		if err := identitycopy.RequireRow(ctx, tx, identityQuery+` FOR KEY SHARE`, msg.SenderID); err != nil {
			return err
		}
		result, err := tx.Exec(ctx, query,
			msg.ID, msg.ConsultationID, msg.SenderID, msg.MessageType, msg.Content, payloadBytes, msg.SentAt,
		)
		if err != nil {
			return fmt.Errorf("save message error: %w", err)
		}
		if result.RowsAffected() == 0 {
			return matchSavedMessage(ctx, tx, msg, payloadBytes)
		}
		payload, _ := msg.Payload.(map[string]any)
		fileURL, _ := payload["file_url"].(string)
		if fileURL == "" {
			return nil
		}
		return appendAttachment(ctx, tx, msg.ConsultationID, fileURL)
	})
}

func matchSavedMessage(ctx context.Context, tx pgx.Tx, msg *Message, payload []byte) error {
	const query = `
		SELECT sent_at FROM consultation_messages
		WHERE id = $1 AND consultation_id = $2 AND sender_id = $3 AND message_type = $4
		  AND content = $5 AND payload IS NOT DISTINCT FROM $6::jsonb
	`
	var sentAt time.Time
	err := tx.QueryRow(ctx, query, msg.ID, msg.ConsultationID, msg.SenderID, msg.MessageType, msg.Content, payload).Scan(&sentAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrMessageConflict
	}
	if err != nil {
		return fmt.Errorf("match saved consultation message: %w", err)
	}
	msg.SentAt = sentAt.UTC()
	return nil
}

func lockMessageConsultation(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	var status string
	err := tx.QueryRow(ctx, `SELECT status FROM consultations WHERE id = $1 FOR SHARE`, id).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrInvalidSessionState
	}
	if err != nil {
		return fmt.Errorf("lock consultation for message: %w", err)
	}
	if !statusAllowsRoom(status) {
		return ErrInvalidSessionState
	}
	return nil
}

func (r *Repository) ListMessages(ctx context.Context, consultationID uuid.UUID, limit int) ([]Message, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	query := `
		SELECT id, consultation_id, sender_id, message_type, content, payload, sent_at
		FROM consultation_messages
		WHERE consultation_id = $1
		ORDER BY sent_at ASC
		LIMIT $2
	`
	rows, err := r.pool.Query(ctx, query, consultationID, limit)
	if err != nil {
		return nil, fmt.Errorf("list messages error: %w", err)
	}
	defer rows.Close()

	messages := make([]Message, 0)
	for rows.Next() {
		var m Message
		var payloadRaw []byte
		if err := rows.Scan(&m.ID, &m.ConsultationID, &m.SenderID, &m.MessageType, &m.Content, &payloadRaw, &m.SentAt); err != nil {
			return nil, err
		}
		if len(payloadRaw) > 0 {
			_ = json.Unmarshal(payloadRaw, &m.Payload)
		}
		messages = append(messages, m)
	}
	return messages, rows.Err()
}

func (r *Repository) FileSummary(ctx context.Context, id uuid.UUID, summary string, prescriptionJSON []byte, actor audit.Actor) error {
	query := `
		UPDATE consultations
		SET medical_summary = $1,
		    prescription_data = $2,
		    status = 'SUMMARY_FILED',
		    actual_ended_at = COALESCE(actual_ended_at, CURRENT_TIMESTAMP),
		    updated_at = CURRENT_TIMESTAMP
		WHERE id = $3 AND status IN ('CONSULTATION_ENDED', 'ACTIVE')
	`
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		changed, err := ordersaga.Consultation.Exec(ctx, tx, id, query, summary, prescriptionJSON, id)
		if err != nil {
			return fmt.Errorf("file summary error: %w", err)
		}
		if !changed {
			return ErrInvalidSessionState
		}
		return audit.Append(ctx, tx, "consultation", actor.Entry("CONSULTATION_SUMMARY", "CONSULTATION", id.String(), nil))
	})
}
