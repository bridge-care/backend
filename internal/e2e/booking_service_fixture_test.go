package e2e_test

import (
	"context"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/bridge-care/backend/internal/platform/events"
	"github.com/bridge-care/backend/internal/platform/token"
	"github.com/bridge-care/backend/internal/platform/token/tokentest"
	"github.com/bridge-care/backend/internal/testutil"
)

type bookingServiceFixture struct {
	orderServiceFixture
	patientID                    uuid.UUID
	patient, other, nurse, admin string
	republish                    func(context.Context) ([]byte, error)
}

func setupBookingService(t *testing.T) bookingServiceFixture {
	t.Helper()
	base := testutil.SetupIsolatedTestEnv(t)
	bookingDB, bookingDSN := testutil.CreateDatabase(t, base, "booking_flow")
	paymentDB, paymentDSN := testutil.CreateDatabase(t, base, "booking_flow_payment")
	nats := testutil.StartNATS(t)
	signer := tokentest.NewSigner(t)
	jwks := httptest.NewServer(token.NewJWKSHandler(signer.PublicKey()))
	t.Cleanup(jwks.Close)
	dir := t.TempDir()
	for _, name := range []string{"booking", "payment"} {
		path := filepath.Join("services", name, "migrations")
		if err := os.CopyFS(filepath.Join(dir, path), os.DirFS(filepath.Join(testutil.BackendRoot(), path))); err != nil {
			t.Fatal(err)
		}
	}
	bookingBinary := buildServiceBinary(t, dir, "booking", "./services/booking/cmd")
	paymentBinary := buildServiceBinary(t, dir, "payment", "./services/payment/cmd")
	ports := reserveServicePorts(t)
	bookingURL, paymentURL := "http://127.0.0.1:"+ports[0], "http://127.0.0.1:"+ports[1]
	common := []string{"APP_ENV=test", "HTTP_HOST=127.0.0.1", "NATS_URL=" + nats.URL, "REDIS_URL=" + base.RedisURL,
		"IDENTITY_JWKS_URL=" + jwks.URL + token.JWKSPath, "PAYMENT_BOOKING_TOKEN=booking-token"}
	bookingEnv := append(append([]string{}, common...), "DATABASE_URL="+bookingDSN, "HTTP_PORT="+ports[0], "PAYMENT_GRPC_ADDR=127.0.0.1:"+ports[2])
	paymentEnv := append(append([]string{}, common...), "DATABASE_URL="+paymentDSN, "HTTP_PORT="+ports[1], "PAYMENT_GRPC_PORT="+ports[2],
		"PAYMENT_AMBULANCE_TOKEN=ambulance-token", "PAYMENT_CONSULTATION_TOKEN=consultation-token", "MIDTRANS_SERVER_KEY="+fixtureWebhookKey)
	startServiceProcess(t, bookingBinary, dir, bookingURL, bookingEnv)
	patient, other, nurse := uuid.New(), uuid.New(), uuid.New()
	providerID := sagaProvider.String()
	f := bookingServiceFixture{
		orderServiceFixture: orderServiceFixture{owner: &testutil.TestEnv{PGPool: bookingDB, RedisClient: base.RedisClient}, payment: paymentDB, apiURL: bookingURL, paymentURL: paymentURL,
			startPayment: func() func() { return startServiceProcess(t, paymentBinary, dir, paymentURL, paymentEnv) }},
		patientID: patient,
		patient:   tokentest.Access(t, signer, token.Claims{UserID: patient.String(), Role: "PATIENT"}),
		other:     tokentest.Access(t, signer, token.Claims{UserID: other.String(), Role: "PATIENT"}),
		nurse:     tokentest.Access(t, signer, token.Claims{UserID: nurse.String(), Role: "NURSE", ProviderID: &providerID, IsVerified: true}),
		admin:     tokentest.Access(t, signer, token.Claims{UserID: uuid.NewString(), Role: "ADMIN"}),
		republish: func(ctx context.Context) ([]byte, error) {
			cmd := exec.CommandContext(ctx, bookingBinary, "republish", "orders")
			cmd.Dir, cmd.Env = dir, bookingEnv
			return cmd.CombinedOutput()
		},
	}
	f.seedIdentity(t, other, nurse)
	return f
}

func (f bookingServiceFixture) seedIdentity(t *testing.T, other, nurse uuid.UUID) {
	t.Helper()
	ctx := t.Context()
	db := f.owner.PGPool
	if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		for id, role := range map[uuid.UUID]string{f.patientID: "PATIENT", other: "PATIENT", nurse: "NURSE"} {
			if err := events.Append(ctx, tx, "identity", "user_changed", id.String(), map[string]any{
				"id": id, "role": role, "is_active": true, "full_name": "Fixture", "email": "fixture@example.test", "phone_number": "0812345678",
			}); err != nil {
				return err
			}
		}
		return events.Append(ctx, tx, "identity", "provider_changed", sagaProvider.String(), map[string]any{
			"id": sagaProvider, "user_id": nurse, "is_verified": true, "hourly_rate": 150000, "specialization": "General", "str_number": "TEST-STR",
		})
	}); err != nil {
		t.Fatal(err)
	}
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		var ready bool
		err := db.QueryRow(ctx, `SELECT (SELECT count(*) FROM booking_users)=3 AND EXISTS (SELECT 1 FROM booking_providers WHERE id=$1)`, sagaProvider).Scan(&ready)
		return ready, err
	})
}
