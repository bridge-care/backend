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

type CursorFilter struct {
	Action     string
	EntityType string
	CursorTime *time.Time
	CursorID   *uuid.UUID
	Limit      int
}

type Logger interface {
	Record(ctx context.Context, entry Entry) error
	RecordAsync(entry Entry)
	List(ctx context.Context, limit, offset int) ([]Record, error)
	ListCursor(ctx context.Context, f CursorFilter) ([]Record, bool, error)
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
		clipString(entry.ActorName, 100),
		clipString(entry.UserRole, 30),
		clipString(entry.Action, 30),
		entry.Description,
		clipString(entry.EntityType, 30),
		clipString(entry.EntityID, 64),
		changesJSON,
		clipString(entry.IPAddress, 45),
		entry.UserAgent,
	)
	return err
}

func clipString(val string, maxLen int) string {
	runes := []rune(val)
	if len(runes) <= maxLen {
		return val
	}
	return string(runes[:maxLen])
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

	return scanAuditRows(rows)
}

func (s *AuditService) ListCursor(ctx context.Context, f CursorFilter) ([]Record, bool, error) {
	if s.db == nil {
		return []Record{}, false, nil
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}

	query := `
		SELECT id, user_id, actor_name, user_role, action, description,
		       entity_type, entity_id, changes, ip_address, user_agent, created_at
		FROM audit_logs
		WHERE ($1 = '' OR action = $1)
		  AND ($2 = '' OR entity_type = $2)
		  AND ($3::timestamptz IS NULL OR $4::uuid IS NULL OR (created_at, id) < ($3, $4::uuid))
		ORDER BY created_at DESC, id DESC
		LIMIT $5
	`
	rows, err := s.db.Query(ctx, query, f.Action, f.EntityType, f.CursorTime, f.CursorID, limit+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()

	records, err := scanAuditRows(rows)
	if err != nil {
		return nil, false, err
	}
	hasMore := len(records) > limit
	if hasMore {
		records = records[:limit]
	}
	return records, hasMore, nil
}

func scanAuditRows(rows interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
}) ([]Record, error) {
	records := make([]Record, 0)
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

func FormatProviderRejected(adminName, nakesName, reason string) string {
	return fmt.Sprintf("Administrator %s menolak verifikasi berkas STR/SIP %s dengan alasan: %s", adminName, nakesName, reason)
}

func FormatRefundCompleted(adminName, orderID string, amount decimal.Decimal) string {
	return fmt.Sprintf("Administrator %s menyelesaikan pengembalian dana pesanan %s senilai Rp %s ke buku besar DEBIT", adminName, orderID, amount.StringFixed(2))
}

func FormatServiceMutated(adminName, verb, serviceName string) string {
	return fmt.Sprintf("Administrator %s %s layanan katalog %s", adminName, verb, serviceName)
}

func FormatFleetMutated(adminName, verb, plate string) string {
	return fmt.Sprintf("Administrator %s %s unit armada ambulans %s", adminName, verb, plate)
}
