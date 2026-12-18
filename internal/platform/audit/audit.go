package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

type Entry struct {
	UserID      *uuid.UUID
	ActorName   string
	UserRole    string
	Action      string
	Description string
	EntityType  string
	EntityID    string
	Changes     map[string]any
	IPAddress   string
	UserAgent   string
}

type Record struct {
	ID          uuid.UUID      `json:"id"`
	UserID      *uuid.UUID     `json:"user_id"`
	ActorName   string         `json:"actor_name"`
	UserRole    string         `json:"user_role"`
	Action      string         `json:"action"`
	Description string         `json:"description"`
	EntityType  string         `json:"entity_type"`
	EntityID    string         `json:"entity_id"`
	Changes     map[string]any `json:"changes"`
	IPAddress   string         `json:"ip_address"`
	UserAgent   string         `json:"user_agent"`
	CreatedAt   time.Time      `json:"created_at"`
}

type Logger interface {
	Record(ctx context.Context, entry Entry) error
	RecordAsync(entry Entry)
	List(ctx context.Context, limit, offset int) ([]Record, error)
}

type AuditService struct {
	db *pgxpool.Pool
}

func NewAuditService(db *pgxpool.Pool) *AuditService {
	return &AuditService{db: db}
}

func (s *AuditService) Record(ctx context.Context, entry Entry) error {
	if s.db == nil {
		return nil
	}

	changesJSON, err := json.Marshal(entry.Changes)
	if err != nil {
		changesJSON = []byte("{}")
	}

	query := `
		INSERT INTO audit_logs (
			user_id, actor_name, user_role, action, description,
			entity_type, entity_id, changes, ip_address, user_agent
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
	`

	_, err = s.db.Exec(ctx, query,
		entry.UserID,
		entry.ActorName,
		entry.UserRole,
		entry.Action,
		entry.Description,
		entry.EntityType,
		entry.EntityID,
		changesJSON,
		entry.IPAddress,
		entry.UserAgent,
	)
	return err
}

func (s *AuditService) RecordAsync(entry Entry) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.Record(ctx, entry); err != nil {
			slog.Error("audit_record_async_failed", slog.String("error", err.Error()), slog.String("action", entry.Action))
		}
	}()
}

func (s *AuditService) List(ctx context.Context, limit, offset int) ([]Record, error) {
	if s.db == nil {
		return []Record{}, nil
	}

	if limit <= 0 {
		limit = 50
	}

	query := `
		SELECT id, user_id, actor_name, user_role, action, description,
		       entity_type, entity_id, changes, ip_address, user_agent, created_at
		FROM audit_logs
		ORDER BY created_at DESC
		LIMIT $1 OFFSET $2
	`

	rows, err := s.db.Query(ctx, query, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var records []Record
	for rows.Next() {
		var r Record
		var changesRaw []byte
		err := rows.Scan(
			&r.ID,
			&r.UserID,
			&r.ActorName,
			&r.UserRole,
			&r.Action,
			&r.Description,
			&r.EntityType,
			&r.EntityID,
			&changesRaw,
			&r.IPAddress,
			&r.UserAgent,
			&r.CreatedAt,
		)
		if err != nil {
			return nil, err
		}
		if len(changesRaw) > 0 {
			_ = json.Unmarshal(changesRaw, &r.Changes)
		}
		records = append(records, r)
	}

	return records, rows.Err()
}

func FormatBookingCreated(patientName, serviceName, providerName string) string {
	return fmt.Sprintf("Pasien %s melakukan reservasi layanan %s untuk perawat/nakes %s", patientName, serviceName, providerName)
}

func FormatPaymentSettled(payerName string, amount decimal.Decimal, orderID string) string {
	return fmt.Sprintf("Pembayaran tagihan pesanan %s senilai Rp %s berhasil diverifikasi untuk %s", orderID, amount.StringFixed(2), payerName)
}

func FormatNakesVerified(adminName, nakesName, role string) string {
	return fmt.Sprintf("Administrator %s memverifikasi berkas STR/SIP dan mengaktifkan izin praktik %s (%s)", adminName, nakesName, role)
}

func FormatAmbulanceDispatched(dispatcherName, unitNumber, patientAddress string) string {
	return fmt.Sprintf("Petugas %s menugaskan armada ambulans unit %s menuju lokasi darurat: %s", dispatcherName, unitNumber, patientAddress)
}

func FormatConsultationCompleted(doctorName, patientName string) string {
	return fmt.Sprintf("Dokter %s menyelesaikan sesi telekonsultasi dengan pasien %s", doctorName, patientName)
}
