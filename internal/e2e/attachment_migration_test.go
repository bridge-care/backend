package e2e

import (
	"fmt"
	"os"
	"testing"

	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/authz"
	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/services/identity/storage"
)

func TestAttachmentMigrationBackfillsLegacyMessages(t *testing.T) {
	env := testutil.SetupIsolatedTestEnv(t)
	ctx := t.Context()
	if err := database.SeedAll(ctx, env.PGPool); err != nil {
		t.Fatal(err)
	}
	if err := database.RollbackMigration(ctx, env.PGPool, testutil.MigrationsDir(), 1); err != nil {
		t.Fatal(err)
	}
	doctor := uuid.MustParse("20000000-0000-0000-0000-000000000002")
	provider := uuid.MustParse("21000000-0000-0000-0000-000000000002")
	patient := uuid.MustParse("60000000-0000-0000-0000-000000000006")
	consultation, attachment, credential := uuid.New(), uuid.New(), uuid.New()
	execAttachmentSQL(t, env.PGPool, `INSERT INTO consultations(id,consultation_code,patient_id,doctor_id,price,status) VALUES ($1,'LEGACY',$2,$3,10000,'CONSULTATION_ENDED')`, consultation, patient, provider)
	execAttachmentSQL(t, env.PGPool, `INSERT INTO uploaded_files(id,uploader_id,stored_filename,mime_type,size_bytes) VALUES ($1,$3,'attachment.pdf','application/pdf',12),($2,$4,'credential.pdf','application/pdf',12)`, attachment, credential, patient, doctor)
	credentialURL := fmt.Sprintf("/api/v1/uploads/%s", credential)
	execAttachmentSQL(t, env.PGPool, `UPDATE healthcare_providers SET str_document_url=$1 WHERE id=$2`, credentialURL, provider)
	execAttachmentSQL(t, env.PGPool, `INSERT INTO consultation_messages(consultation_id,sender_id,content,payload) VALUES ($1,$2,'attachment',jsonb_build_object('file_url',$3::text)),($1,$4,'credential',jsonb_build_object('file_url',$5::text))`, consultation, patient, fmt.Sprintf("/api/v1/uploads/%s", attachment), doctor, credentialURL)
	if err := database.RunMigrations(ctx, env.PGPool, os.DirFS(testutil.MigrationsDir())); err != nil {
		t.Fatal(err)
	}
	repo := storage.NewRepository(env.PGPool)
	if _, err := repo.GetFileForAuthorizedUser(ctx, attachment, authz.Subject{UserID: doctor, ProviderID: &provider, Role: "DOCTOR"}); err != nil {
		t.Fatal(err)
	}
	assertAttachmentDenied(t, repo, credential, authz.Subject{UserID: patient, Role: "PATIENT"})
}
