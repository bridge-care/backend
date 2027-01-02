package e2e_test

import (
	"context"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/bridge-care/backend/internal/platform/events"
	"github.com/bridge-care/backend/internal/platform/token"
	"github.com/bridge-care/backend/internal/platform/token/tokentest"
	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/services/consultation"
)

type consultationServiceFixture struct {
	orderServiceFixture
	consultationURL   string
	startConsultation func() func()
	stopConsultation  func()
	republish         func(context.Context) ([]byte, error)
	request           consultation.CreateConsultationRequest
	patient           uuid.UUID
	bearer            string
	admin             string
}

func setupConsultationService(t *testing.T) consultationServiceFixture {
	t.Helper()
	base := testutil.SetupIsolatedTestEnv(t)
	consultationDB, consultationDSN := testutil.CreateDatabase(t, base, "consultation_flow")
	paymentDB, paymentDSN := testutil.CreateDatabase(t, base, "consultation_flow_payment")
	nats := testutil.StartNATS(t)
	signer := tokentest.NewSigner(t)
	jwks := httptest.NewServer(token.NewJWKSHandler(signer.PublicKey()))
	t.Cleanup(jwks.Close)
	dir := t.TempDir()
	for _, service := range []string{"consultation", "payment"} {
		path := filepath.Join("services", service, "migrations")
		if err := os.CopyFS(filepath.Join(dir, path), os.DirFS(filepath.Join(testutil.BackendRoot(), path))); err != nil {
			t.Fatal(err)
		}
	}
	consultationBinary := buildServiceBinary(t, dir, "consultation", "./services/consultation/cmd")
	paymentBinary := buildServiceBinary(t, dir, "payment", "./services/payment/cmd")
	ports := reserveServicePorts(t)
	consultationURL, paymentURL := "http://127.0.0.1:"+ports[0], "http://127.0.0.1:"+ports[1]
	common := []string{"APP_ENV=test", "HTTP_HOST=127.0.0.1", "NATS_URL=" + nats.URL, "REDIS_URL=" + base.RedisURL,
		"IDENTITY_JWKS_URL=" + jwks.URL + token.JWKSPath, "PAYMENT_CONSULTATION_TOKEN=consultation-token"}
	consultationEnv := append(append([]string{}, common...), "DATABASE_URL="+consultationDSN, "HTTP_PORT="+ports[0], "PAYMENT_GRPC_ADDR=127.0.0.1:"+ports[2])
	paymentEnv := append(append([]string{}, common...), "DATABASE_URL="+paymentDSN, "HTTP_PORT="+ports[1], "PAYMENT_GRPC_PORT="+ports[2],
		"PAYMENT_BOOKING_TOKEN=booking-token", "PAYMENT_AMBULANCE_TOKEN=ambulance-token", "MIDTRANS_SERVER_KEY="+fixtureWebhookKey)
	startConsultation := func() func() {
		return startServiceProcess(t, consultationBinary, dir, consultationURL, consultationEnv)
	}
	stopConsultation := startConsultation()
	patient, doctor := uuid.New(), uuid.New()
	start := tomorrowJakartaHour(11)
	fixture := consultationServiceFixture{
		orderServiceFixture: orderServiceFixture{owner: &testutil.TestEnv{PGPool: consultationDB}, payment: paymentDB, paymentURL: paymentURL,
			startPayment: func() func() { return startServiceProcess(t, paymentBinary, dir, paymentURL, paymentEnv) }},
		consultationURL: consultationURL, startConsultation: startConsultation, stopConsultation: stopConsultation, patient: patient,
		republish: func(ctx context.Context) ([]byte, error) {
			cmd := exec.CommandContext(ctx, consultationBinary, "republish", "orders")
			cmd.Dir, cmd.Env = dir, consultationEnv
			return cmd.CombinedOutput()
		},
		request: consultation.CreateConsultationRequest{DoctorID: doctor, ScheduledStart: &start},
		bearer:  tokentest.Access(t, signer, token.Claims{UserID: patient.String(), Role: "PATIENT"}),
		admin:   tokentest.Access(t, signer, token.Claims{UserID: uuid.NewString(), Role: "ADMIN"}),
	}
	fixture.seedIdentity(t)
	return fixture
}

func (f consultationServiceFixture) seedIdentity(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	db := f.owner.PGPool
	doctor, doctorUser, file := f.request.DoctorID, uuid.New(), uuid.New()
	if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		for id, role := range map[uuid.UUID]string{f.patient: "PATIENT", doctorUser: "DOCTOR"} {
			if err := events.Append(ctx, tx, "identity", "user_changed", id.String(), map[string]any{
				"id": id, "role": role, "is_active": true, "full_name": "Fixture", "email": "fixture@example.test", "phone_number": "0812345678",
			}); err != nil {
				return err
			}
		}
		if err := events.Append(ctx, tx, "identity", "provider_changed", doctor.String(), map[string]any{
			"id": doctor, "user_id": doctorUser, "is_verified": true, "hourly_rate": 150000,
		}); err != nil {
			return err
		}
		return events.Append(ctx, tx, "identity", "file_uploaded", file.String(), map[string]any{"id": file, "uploader_id": f.patient})
	}); err != nil {
		t.Fatal(err)
	}
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		var ready bool
		err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM consultation_users WHERE id=$1) AND EXISTS (SELECT 1 FROM consultation_providers WHERE id=$2) AND EXISTS (SELECT 1 FROM consultation_files WHERE id=$3 AND uploader_id=$1)`, f.patient, doctor, file).Scan(&ready)
		return ready, err
	})
	if _, err := db.Exec(ctx, `INSERT INTO doctor_schedules (doctor_id,day_of_week,start_time,end_time,max_quota) VALUES ($1,$2,'00:00','23:59',5)`, doctor, int(f.request.ScheduledStart.Add(7*time.Hour).Weekday())); err != nil {
		t.Fatal(err)
	}
}
