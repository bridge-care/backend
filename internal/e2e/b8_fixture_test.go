package e2e_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/events"
	"github.com/bridge-care/backend/internal/platform/token"
	"github.com/bridge-care/backend/internal/platform/token/tokentest"
	"github.com/bridge-care/backend/internal/testutil"
)

const b8Origin = "https://app.bridgecare.test"

type b8Fixture struct {
	b7Fixture
	cache        *testutil.TestEnv
	patient      string
	admin        string
	driver       string
	startReplica func() string
}

func setupB8(t *testing.T) b8Fixture {
	t.Helper()
	infra := testutil.SetupTestEnv(t)
	ambulance, ambulanceDSN := testutil.CreateDatabase(t, infra, "a_"+uuid.NewString()[:8])
	payment, paymentDSN := testutil.CreateDatabase(t, infra, "p_"+uuid.NewString()[:8])
	nats := testutil.StartNATS(t)
	dir := t.TempDir()
	for _, path := range []string{"services/ambulance/migrations", "services/payment/migrations"} {
		if err := os.CopyFS(filepath.Join(dir, path), os.DirFS(filepath.Join(testutil.BackendRoot(), path))); err != nil {
			t.Fatal(err)
		}
	}
	ambulanceBinary := buildB7(t, dir, "ambulance", "./services/ambulance/cmd")
	paymentBinary := buildB7(t, dir, "payment", "./services/payment/cmd")
	signer := tokentest.NewSigner(t)
	jwks := httptest.NewServer(token.NewJWKSHandler(signer.PublicKey()))
	t.Cleanup(jwks.Close)
	ports := b7Ports(t)
	paymentURL := "http://127.0.0.1:" + ports[1]
	common := []string{"APP_ENV=test", "HTTP_HOST=127.0.0.1", "NATS_URL=" + nats.URL, "REDIS_URL=" + infra.RedisURL,
		"IDENTITY_JWKS_URL=" + jwks.URL + token.JWKSPath, "PAYMENT_AMBULANCE_TOKEN=b8-ambulance"}
	startAmbulance := func(port string) string {
		uri := "http://127.0.0.1:" + port
		env := append(append([]string{}, common...), "DATABASE_URL="+ambulanceDSN, "HTTP_PORT="+port,
			"PAYMENT_GRPC_ADDR=127.0.0.1:"+ports[2], "CORS_ALLOWED_ORIGINS="+b8Origin)
		startB7Process(t, ambulanceBinary, dir, uri, env)
		return uri
	}
	apiURL := startAmbulance(ports[0])
	fixture := b7Fixture{mono: &testutil.TestEnv{PGPool: ambulance}, payment: payment, apiURL: apiURL, paymentURL: paymentURL, startPayment: func() func() {
		env := append(append([]string{}, common...), "DATABASE_URL="+paymentDSN, "HTTP_PORT="+ports[1],
			"PAYMENT_GRPC_PORT="+ports[2], "MIDTRANS_SERVER_KEY="+b7WebhookKey)
		return startB7Process(t, paymentBinary, dir, paymentURL, env)
	}}
	auth := func(id uuid.UUID, role string) string {
		return tokentest.Access(t, signer, token.Claims{UserID: id.String(), Role: role, Email: "fixture@bridgecare.test"})
	}
	patientID, driverID, distantDriverID := uuid.New(), uuid.New(), uuid.New()
	projectB8Users(t, nats.URL, fixture.mono, map[uuid.UUID]string{patientID: "PATIENT", driverID: "AMBULANCE_DRIVER", distantDriverID: "AMBULANCE_DRIVER"})
	seedB8Fleet(t, fixture.mono, driverID, distantDriverID)
	return b8Fixture{b7Fixture: fixture, cache: infra, patient: auth(patientID, "PATIENT"), admin: auth(uuid.New(), "ADMIN"),
		driver: auth(driverID, "AMBULANCE_DRIVER"), startReplica: func() string { return startAmbulance(b7Ports(t)[0]) }}
}

func projectB8Users(t *testing.T, natsURL string, env *testutil.TestEnv, users map[uuid.UUID]string) {
	t.Helper()
	bus, err := events.NewNATSBus(natsURL, "b8-identity-fixture")
	if err != nil {
		t.Fatal(err)
	}
	defer bus.Close()
	for id, role := range users {
		evt := events.Event{ID: uuid.New(), Source: "identity", Name: "user_changed", AggregateID: id.String(), Version: 1, OccurredAt: time.Now(),
			Data: json.RawMessage(`{"id":"` + id.String() + `","role":"` + role + `","is_active":true,"full_name":"B8 User","email":"fixture@bridgecare.test","phone_number":"081234567890"}`)}
		if err := bus.Publish(t.Context(), evt, 0); err != nil {
			t.Fatal(err)
		}
		testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
			var active bool
			err := env.PGPool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM ambulance_users WHERE id=$1 AND version=1 AND is_active)`, id).Scan(&active)
			return active, err
		})
	}
}

func seedB8Fleet(t *testing.T, env *testutil.TestEnv, driver, distantDriver uuid.UUID) {
	t.Helper()
	if _, err := env.PGPool.Exec(t.Context(), `INSERT INTO ambulance_coverage_areas (area_code,area_name,boundary,base_fare,per_km_fare)
	 VALUES ('B8-JKT','Jakarta',ST_GeomFromText('POLYGON((106.75 -6.30,106.90 -6.30,106.90 -6.15,106.75 -6.15,106.75 -6.30))',4326),150000,15000)`); err != nil {
		t.Fatal(err)
	}
	if _, err := env.PGPool.Exec(t.Context(), `INSERT INTO ambulance_fleets (vehicle_plate_number,model_name,driver_id,operational_status,current_location,latitude,longitude)
	 VALUES ('B 1122 EM','Test fleet',$1,'AVAILABLE',ST_SetSRID(ST_MakePoint(106.84,-6.19),4326),-6.19,106.84),
	 ('B 3344 EM','Distant fleet',$2,'AVAILABLE',ST_SetSRID(ST_MakePoint(106.87,-6.27),4326),-6.27,106.87)`, driver, distantDriver); err != nil {
		t.Fatal(err)
	}
}
