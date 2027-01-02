package e2e

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bridge-care/backend/internal/platform/authz"
	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/platform/events"
	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/services/consultation"
	"github.com/bridge-care/backend/services/identity/storage"
)

func TestConsultationAttachmentAccess(t *testing.T) {
	env := testutil.SetupIsolatedTestEnv(t)
	cons, _ := testutil.CreateDatabase(t, env, "consultation")
	accounts, _ := testutil.CreateDatabase(t, env, "identity")
	for name, pool := range map[string]*pgxpool.Pool{"consultation": cons, "identity": accounts} {
		dir := filepath.Join(testutil.BackendRoot(), "services", name, "migrations")
		if err := database.RunServiceMigrations(t.Context(), pool, os.DirFS(dir)); err != nil {
			t.Fatal(err)
		}
	}
	patient, doctor, provider := uuid.New(), uuid.New(), uuid.New()
	execAttachmentSQL(t, accounts, `INSERT INTO users(id,email,password_hash,full_name,phone_number,role) VALUES ($1,'patient@example.net','test','Patient','0811','PATIENT'),($2,'doctor@example.net','test','Doctor','0812','DOCTOR')`, patient, doctor)
	execAttachmentSQL(t, accounts, `INSERT INTO healthcare_providers(id,user_id,str_number,specialization,hourly_rate) VALUES ($1,$2,'STR-1','General',10000)`, provider, doctor)
	execAttachmentSQL(t, cons, `INSERT INTO consultation_users(id,role,is_active,full_name,email,phone_number) VALUES ($1,'PATIENT',TRUE,'Patient','patient@example.net','0811')`, patient)
	execAttachmentSQL(t, cons, `INSERT INTO consultation_providers(id,user_id,is_verified,hourly_rate) VALUES ($1,$2,TRUE,10000)`, provider, doctor)
	files := storage.NewRepository(accounts)
	peer := authz.Subject{UserID: doctor, ProviderID: &provider, Role: "DOCTOR"}
	for _, purpose := range []string{"CONSULTATION_ATTACHMENT", "STR", "SIP"} {
		t.Run(purpose, func(t *testing.T) {
			session := uuid.New()
			execAttachmentSQL(t, cons, `INSERT INTO consultations(id,consultation_code,patient_id,doctor_id,price,status) VALUES ($1,$2,$3,$4,10000,'ACTIVE')`, session, "TEST-"+purpose, patient, provider)
			verifyAttachmentAccess(t, cons, accounts, files, patient, session, peer, purpose)
		})
	}
}

func verifyAttachmentAccess(t *testing.T, cons, accounts *pgxpool.Pool, files *storage.Repository, patient, session uuid.UUID, peer authz.Subject, purpose string) {
	t.Helper()
	ctx := t.Context()
	fileID := uuid.New()
	if err := files.InsertFile(ctx, &storage.FileMetadata{ID: fileID, UploaderID: patient, StoredFilename: fileID.String() + ".pdf", MIMEType: "application/pdf", SizeBytes: 10, Purpose: purpose, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	message := &consultation.Message{ID: uuid.New(), ConsultationID: session, SenderID: patient, MessageType: "DOCUMENT", Content: "private message", Payload: map[string]any{"file_url": "/api/v1/uploads/" + fileID.String()}, SentAt: time.Now()}
	if err := consultation.NewRepository(cons).SaveMessage(ctx, message); err != nil {
		t.Fatal(err)
	}
	var event events.Event
	err := cons.QueryRow(ctx, `SELECT id, source, name, aggregate_id, seq, payload FROM outbox WHERE source='consultation' AND name='attachment_shared' AND payload->>'file_id'=$1`, fileID.String()).Scan(&event.ID, &event.Source, &event.Name, &event.AggregateID, &event.Version, &event.Data)
	if err != nil {
		t.Fatalf("message did not queue attachment_shared: %v", err)
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(event.Data, &payload); err != nil || len(payload) != 4 || payload["patient_user_id"] == nil || payload["doctor_user_id"] == nil || payload["consultation_id"] == nil {
		t.Fatalf("unexpected attachment payload: %s, %v", event.Data, err)
	}
	execAttachmentSQL(t, cons, `UPDATE consultations SET status='SUMMARY_FILED' WHERE id=$1`, session)
	deliverAttachmentAndCheck(t, accounts, files, fileID, peer, purpose, event)
	if purpose == "CONSULTATION_ATTACHMENT" {
		checkReplayedAttachment(t, cons, accounts, files, fileID, peer, event.Version)
	}
}

func checkReplayedAttachment(t *testing.T, cons, accounts *pgxpool.Pool, files *storage.Repository, fileID uuid.UUID, peer authz.Subject, previousVersion int64) {
	t.Helper()
	ctx := t.Context()
	execAttachmentSQL(t, accounts, `DELETE FROM identity_attachment_grants WHERE file_id=$1`, fileID)
	if err := consultation.RepublishAttachments(ctx, cons); err != nil {
		t.Fatal(err)
	}
	var event events.Event
	if err := cons.QueryRow(ctx, `SELECT id, source, name, aggregate_id, seq, payload FROM outbox WHERE source='consultation' AND name='attachment_shared' AND payload->>'file_id'=$1 AND seq>$2`, fileID.String(), previousVersion).Scan(&event.ID, &event.Source, &event.Name, &event.AggregateID, &event.Version, &event.Data); err != nil {
		t.Fatalf("attachment was not replayed: %v", err)
	}
	if err := events.NewProcessor(accounts).Process(ctx, storage.AttachmentSubscription(), event, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := files.GetFileForAuthorizedUser(ctx, fileID, peer); err != nil {
		t.Fatalf("assigned doctor could not download after replay: %v", err)
	}
}

func deliverAttachmentAndCheck(t *testing.T, accounts *pgxpool.Pool, files *storage.Repository, fileID uuid.UUID, peer authz.Subject, purpose string, event events.Event) {
	t.Helper()
	ctx := t.Context()
	processor := events.NewProcessor(accounts)
	sub := storage.AttachmentSubscription()
	if purpose == "CONSULTATION_ATTACHMENT" {
		delivered := make(chan error, 1)
		time.AfterFunc(100*time.Millisecond, func() { delivered <- processor.Process(ctx, sub, event, 1) })
		if _, err := files.GetFileForAuthorizedUser(ctx, fileID, peer); err != nil {
			t.Fatalf("assigned doctor could not download after delayed event: %v", err)
		}
		if err := <-delivered; err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []uuid.UUID{event.ID, uuid.New()} {
		event.ID = id
		if err := processor.Process(ctx, sub, event, 1); err != nil {
			t.Fatal(err)
		}
	}
	var count int
	want := 0
	if purpose == "CONSULTATION_ATTACHMENT" {
		want = 2
	}
	if err := accounts.QueryRow(ctx, `SELECT count(*) FROM identity_attachment_grants WHERE file_id=$1`, fileID).Scan(&count); err != nil || count != want {
		t.Fatalf("attachment grants after repeated delivery: %d, want %d: %v", count, want, err)
	}
	if purpose != "CONSULTATION_ATTACHMENT" {
		assertAttachmentDenied(t, files, fileID, peer)
		return
	}
	wrongProvider := uuid.New()
	for _, subject := range []authz.Subject{
		{UserID: uuid.New(), Role: "PATIENT"},
		{UserID: uuid.New(), ProviderID: &wrongProvider, Role: "DOCTOR"},
		{UserID: peer.UserID, Role: "DOCTOR"},
	} {
		assertAttachmentDenied(t, files, fileID, subject)
	}
}

func assertAttachmentDenied(t *testing.T, files *storage.Repository, fileID uuid.UUID, subject authz.Subject) {
	t.Helper()
	if _, err := files.GetFileForAuthorizedUser(t.Context(), fileID, subject); !errors.Is(err, storage.ErrFileForbidden) {
		t.Fatalf("unauthorized file download: %v", err)
	}
}

func execAttachmentSQL(t *testing.T, pool *pgxpool.Pool, query string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}
