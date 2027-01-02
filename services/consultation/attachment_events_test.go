package consultation_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/identitycopy"
	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/services/consultation"
)

func TestSaveAttachmentWaitsForDoctorCopy(t *testing.T) {
	pool := testutil.SetupTestEnv(t).PGPool
	ctx := t.Context()
	patient, provider, doctor, session, file := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO consultation_users(id,role,is_active,full_name,email,phone_number) VALUES ($1,'PATIENT',TRUE,'Patient','patient@example.net','0811')`, patient); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO consultations(id,consultation_code,patient_id,doctor_id,price,status) VALUES ($1,'TEST-ATTACHMENT',$2,$3,10000,'PAID_WAITING_DOCTOR')`, session, patient, provider); err != nil {
		t.Fatal(err)
	}
	repo := consultation.NewRepository(pool)
	msg := &consultation.Message{ID: uuid.New(), ConsultationID: session, SenderID: patient, MessageType: "DOCUMENT", Content: "attachment", Payload: map[string]any{"file_url": "/api/v1/uploads/" + file.String()}, SentAt: time.Now()}
	if err := repo.SaveMessage(ctx, msg); !errors.Is(err, identitycopy.ErrNotReady) {
		t.Fatalf("save attachment without doctor copy: got %v, want %v", err, identitycopy.ErrNotReady)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO consultation_providers(id,user_id,is_verified,hourly_rate) VALUES ($1,$2,TRUE,10000)`, provider, doctor); err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveMessage(ctx, msg); err != nil {
		t.Fatalf("retry attachment after doctor copy arrives: %v", err)
	}
	var grantedDoctor string
	if err := pool.QueryRow(ctx, `SELECT payload->>'doctor_user_id' FROM outbox WHERE source='consultation' AND name='attachment_shared' AND aggregate_id=$1`, session.String()).Scan(&grantedDoctor); err != nil || grantedDoctor != doctor.String() {
		t.Fatalf("attachment event doctor = %q, want %s (err: %v)", grantedDoctor, doctor, err)
	}
}
