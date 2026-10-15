package consultation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrConsultationNotFound = errors.New("consultation not found")
)

type Repository interface {
	CreateConsultation(ctx context.Context, c *Consultation) error
	GetConsultationByID(ctx context.Context, id uuid.UUID) (*Consultation, error)
	UpdateConsultationStatus(ctx context.Context, id uuid.UUID, status string) error
	StartConsultationSession(ctx context.Context, id uuid.UUID) error
	ListConsultationsByUser(ctx context.Context, userID uuid.UUID, role string) ([]Consultation, error)
	SaveMessage(ctx context.Context, msg *Message) error
	ListMessages(ctx context.Context, consultationID uuid.UUID, limit int) ([]Message, error)
	FileSummary(ctx context.Context, id uuid.UUID, summary string, prescriptionJSON []byte) error
}

type postgresRepository struct {
	pool *pgxpool.Pool
}

func NewRepository(pool *pgxpool.Pool) Repository {
	return &postgresRepository{pool: pool}
}

func (r *postgresRepository) CreateConsultation(ctx context.Context, c *Consultation) error {
	query := `
		INSERT INTO consultations (
			id, consultation_code, patient_id, doctor_id, scheduled_start,
			max_duration_seconds, price, status, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, $10
		)
	`
	_, err := r.pool.Exec(ctx, query,
		c.ID,
		c.ConsultationCode,
		c.PatientID,
		c.DoctorID,
		c.ScheduledStart,
		c.MaxDurationSeconds,
		c.Price,
		c.Status,
		c.CreatedAt,
		c.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("create consultation error: %w", err)
	}
	return nil
}

func (r *postgresRepository) GetConsultationByID(ctx context.Context, id uuid.UUID) (*Consultation, error) {
	query := `
		SELECT id, consultation_code, patient_id, doctor_id, scheduled_start,
		       actual_started_at, actual_ended_at, max_duration_seconds, price,
		       status, medical_summary, prescription_data, created_at, updated_at
		FROM consultations
		WHERE id = $1
	`
	row := r.pool.QueryRow(ctx, query, id)
	var c Consultation
	var prescRaw []byte
	err := row.Scan(
		&c.ID,
		&c.ConsultationCode,
		&c.PatientID,
		&c.DoctorID,
		&c.ScheduledStart,
		&c.ActualStartedAt,
		&c.ActualEndedAt,
		&c.MaxDurationSeconds,
		&c.Price,
		&c.Status,
		&c.MedicalSummary,
		&prescRaw,
		&c.CreatedAt,
		&c.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrConsultationNotFound
		}
		return nil, fmt.Errorf("get consultation by id error: %w", err)
	}
	if len(prescRaw) > 0 {
		_ = json.Unmarshal(prescRaw, &c.PrescriptionData)
	}
	return &c, nil
}

func (r *postgresRepository) UpdateConsultationStatus(ctx context.Context, id uuid.UUID, status string) error {
	query := `
		UPDATE consultations
		SET status = $1, updated_at = CURRENT_TIMESTAMP
		WHERE id = $2
	`
	_, err := r.pool.Exec(ctx, query, status, id)
	if err != nil {
		return fmt.Errorf("update consultation status error: %w", err)
	}
	return nil
}

func (r *postgresRepository) SaveMessage(ctx context.Context, msg *Message) error {
	var payloadBytes []byte
	if msg.Payload != nil {
		payloadBytes, _ = json.Marshal(msg.Payload)
	}

	query := `
		INSERT INTO consultation_messages (id, consultation_id, sender_id, message_type, content, payload, sent_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`
	_, err := r.pool.Exec(ctx, query,
		msg.ID,
		msg.ConsultationID,
		msg.SenderID,
		msg.MessageType,
		msg.Content,
		payloadBytes,
		msg.SentAt,
	)
	if err != nil {
		return fmt.Errorf("save message error: %w", err)
	}
	return nil
}

func (r *postgresRepository) ListMessages(ctx context.Context, consultationID uuid.UUID, limit int) ([]Message, error) {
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

	var messages []Message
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
	return messages, nil
}

func (r *postgresRepository) FileSummary(ctx context.Context, id uuid.UUID, summary string, prescriptionJSON []byte) error {
	query := `
		UPDATE consultations
		SET medical_summary = $1, prescription_data = $2, status = 'SUMMARY_FILED', updated_at = CURRENT_TIMESTAMP
		WHERE id = $3
	`
	_, err := r.pool.Exec(ctx, query, summary, prescriptionJSON, id)
	if err != nil {
		return fmt.Errorf("file summary error: %w", err)
	}
	return nil
}

func (r *postgresRepository) StartConsultationSession(ctx context.Context, id uuid.UUID) error {
	query := `
		UPDATE consultations
		SET status = 'ACTIVE',
		    actual_started_at = COALESCE(actual_started_at, CURRENT_TIMESTAMP),
		    updated_at = CURRENT_TIMESTAMP
		WHERE id = $1 AND status IN ('PENDING_PAYMENT', 'PAID_WAITING_DOCTOR', 'CONFIRMED')
	`
	_, err := r.pool.Exec(ctx, query, id)
	if err != nil {
		return fmt.Errorf("start consultation session error: %w", err)
	}
	return nil
}

func (r *postgresRepository) ListConsultationsByUser(ctx context.Context, userID uuid.UUID, role string) ([]Consultation, error) {
	var query string
	if role == "DOCTOR" {
		query = `
			SELECT id, consultation_code, patient_id, doctor_id, scheduled_start,
			       actual_started_at, actual_ended_at, max_duration_seconds, price,
			       status, medical_summary, prescription_data, created_at, updated_at
			FROM consultations
			WHERE doctor_id = $1
			ORDER BY created_at DESC
		`
	} else {
		query = `
			SELECT id, consultation_code, patient_id, doctor_id, scheduled_start,
			       actual_started_at, actual_ended_at, max_duration_seconds, price,
			       status, medical_summary, prescription_data, created_at, updated_at
			FROM consultations
			WHERE patient_id = $1
			ORDER BY created_at DESC
		`
	}
	rows, err := r.pool.Query(ctx, query, userID)
	if err != nil {
		return nil, fmt.Errorf("list consultations by user error: %w", err)
	}
	defer rows.Close()

	var list []Consultation
	for rows.Next() {
		var c Consultation
		var prescRaw []byte
		if err := rows.Scan(
			&c.ID, &c.ConsultationCode, &c.PatientID, &c.DoctorID, &c.ScheduledStart,
			&c.ActualStartedAt, &c.ActualEndedAt, &c.MaxDurationSeconds, &c.Price,
			&c.Status, &c.MedicalSummary, &prescRaw, &c.CreatedAt, &c.UpdatedAt,
		); err != nil {
			return nil, err
		}
		if len(prescRaw) > 0 {
			_ = json.Unmarshal(prescRaw, &c.PrescriptionData)
		}
		list = append(list, c)
	}
	return list, nil
}
