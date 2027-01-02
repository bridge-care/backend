package e2e_test

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/bridge-care/backend/internal/platform/token"
	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/services/identity/auth"
)

const standalonePassword = "StandaloneTest123!"

var standaloneNames = []string{"identity", "payment", "booking", "consultation", "ambulance", "notification", "reporting"}

var standaloneSeedCounts = map[string]struct {
	query string
	count int
}{
	"identity":     {`SELECT count(*) FROM outbox WHERE source='identity'`, 13},
	"booking":      {`SELECT count(*) FROM provider_services`, 3},
	"consultation": {`SELECT count(*) FROM doctor_schedules`, 5},
	"ambulance":    {`SELECT count(*) FROM ambulance_fleets`, 2},
}

type standaloneFixture struct {
	urls         map[string]string
	dbs          map[string]*pgxpool.Pool
	redis        *redis.Client
	startPayment func() func()
	orderReplay  map[string]func(context.Context) ([]byte, error)
	admin        auth.LoginResponse
	patient      auth.LoginResponse
	doctor       auth.LoginResponse
	other        auth.LoginResponse
}

func setupStandaloneServices(t *testing.T, names ...string) standaloneFixture {
	t.Helper()
	base := testutil.SetupStandaloneTestEnv(t)
	nats := testutil.StartNATS(t)
	dir := t.TempDir()
	ports := standalonePorts(t, len(names)+1)
	f := standaloneFixture{
		urls: make(map[string]string), dbs: make(map[string]*pgxpool.Pool), redis: base.RedisClient,
		orderReplay: make(map[string]func(context.Context) ([]byte, error)),
	}
	paymentAddr := net.JoinHostPort("127.0.0.1", ports[len(names)])
	for idx, name := range names {
		f.urls[name] = "http://127.0.0.1:" + ports[idx]
		pool, dsn := testutil.CreateDatabase(t, base, name)
		f.dbs[name] = pool
		binary := buildServiceBinary(t, dir, name, "./services/"+name+"/cmd")
		env := standaloneEnvironment(name, dsn, nats.URL, base.RedisURL, ports[idx], f.urls["identity"], paymentAddr, ports[len(names)], dir)
		if seed, ok := standaloneSeedCounts[name]; ok {
			path := filepath.Join("services", name, "migrations")
			if err := os.CopyFS(filepath.Join(dir, path), os.DirFS(filepath.Join(testutil.BackendRoot(), path))); err != nil {
				t.Fatal(err)
			}
			verifyServiceSeed(t, binary, dir, env, pool, seed.query, seed.count)
		} else if name == "payment" {
			path := filepath.Join("services", name, "migrations")
			if err := os.CopyFS(filepath.Join(dir, path), os.DirFS(filepath.Join(testutil.BackendRoot(), path))); err != nil {
				t.Fatal(err)
			}
		}
		if name == "payment" {
			f.startPayment = func() func() { return startServiceProcess(t, binary, dir, f.urls[name], env) }
			continue
		}
		switch name {
		case "booking", "consultation", "ambulance":
			f.orderReplay[name] = func(ctx context.Context) ([]byte, error) {
				cmd := exec.CommandContext(ctx, binary, "republish", "orders")
				cmd.Dir, cmd.Env = dir, env
				return cmd.CombinedOutput()
			}
		}
		startServiceProcess(t, binary, dir, f.urls[name], env)
	}
	f.admin = f.login(t, "admin@bridgecare.id")
	f.doctor = f.login(t, "doctor.handoko@bridgecare.id")
	f.other = f.login(t, "sarah.santoso@bridgecare.id")
	f.patient = f.registerPatient(t)
	return f
}

func (f standaloneFixture) orderService(name string) orderServiceFixture {
	return orderServiceFixture{owner: &testutil.TestEnv{PGPool: f.dbs[name]}, apiURL: f.urls[name], payment: f.dbs["payment"], paymentURL: f.urls["payment"]}
}

func standaloneEnvironment(name, dsn, nats, redis, httpPort, identityURL, paymentAddr, paymentPort, dir string) []string {
	env := []string{"APP_ENV=test", "HTTP_HOST=127.0.0.1", "HTTP_PORT=" + httpPort, "DATABASE_URL=" + dsn, "NATS_URL=" + nats, "REDIS_URL=" + redis}
	if name == "identity" {
		return append(env, "USER_DEFAULT_PASSWORD="+standalonePassword, "UPLOADS_DIR="+filepath.Join(dir, "uploads"))
	}
	env = append(env, "IDENTITY_JWKS_URL="+identityURL+token.JWKSPath)
	switch name {
	case "payment":
		return append(env, "PAYMENT_GRPC_PORT="+paymentPort, "PAYMENT_BOOKING_TOKEN=booking-test", "PAYMENT_CONSULTATION_TOKEN=consultation-test", "PAYMENT_AMBULANCE_TOKEN=ambulance-test", "MIDTRANS_SERVER_KEY="+fixtureWebhookKey)
	case "booking", "consultation", "ambulance":
		return append(env, "PAYMENT_GRPC_ADDR="+paymentAddr, fmt.Sprintf("PAYMENT_%s_TOKEN=%s-test", map[string]string{"booking": "BOOKING", "consultation": "CONSULTATION", "ambulance": "AMBULANCE"}[name], name))
	default:
		return env
	}
}

func standalonePorts(t *testing.T, count int) []string {
	t.Helper()
	ports := make([]string, 0, count)
	for range count {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = listener.Close() }()
		_, port, err := net.SplitHostPort(listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		ports = append(ports, port)
	}
	return ports
}

func (f standaloneFixture) login(t *testing.T, email string) auth.LoginResponse {
	t.Helper()
	return decodeResponseData[auth.LoginResponse](t, expectResponse(t, http.MethodPost, f.urls["identity"]+"/api/v1/auth/login", "", "", auth.LoginRequest{Email: email, Password: standalonePassword}, http.StatusOK))
}

func (f standaloneFixture) registerPatient(t *testing.T) auth.LoginResponse {
	t.Helper()
	body := auth.RegisterPatientRequest{Email: "standalone-patient@example.net", Password: standalonePassword, FullName: "Standalone Patient", PhoneNumber: "+6281100980001"}
	registered := decodeResponseData[auth.RegisterResponse](t, expectResponse(t, http.MethodPost, f.urls["identity"]+"/api/v1/auth/register/patient", "", "", body, http.StatusCreated))
	logged := f.login(t, body.Email)
	if registered.UserID != logged.User.ID {
		t.Fatalf("registered user %s differs from login user %s", registered.UserID, logged.User.ID)
	}
	return logged
}

func TestStandaloneServices(t *testing.T) {
	f := setupStandaloneServices(t, standaloneNames...)
	f.startPayment()
	t.Run("identity", f.verifyProvider)
	t.Run("payment_access", f.verifyPaymentAccess)
	t.Run("booking", f.verifyBooking)
	t.Run("booking_cancellation", f.verifyCancellationDuringBilling)
	t.Run("consultation", f.verifyConsultation)
	t.Run("ambulance", f.verifyAmbulance)
	t.Run("logout", f.verifyLogout)
}

func (f standaloneFixture) verifyPaymentAccess(t *testing.T) {
	t.Helper()
	url := f.urls["payment"]
	if f.patient.AccessToken == "" {
		t.Fatal("login did not return an access token")
	}
	expectResponse(t, http.MethodGet, url+"/api/v1/payments", "", "", nil, http.StatusUnauthorized)
	expectResponse(t, http.MethodGet, url+"/api/v1/payments", f.patient.AccessToken, "", nil, http.StatusOK)
	expectResponse(t, http.MethodGet, url+"/api/v1/admin/ledger-entries", f.patient.AccessToken, "", nil, http.StatusForbidden)
}

func (f standaloneFixture) verifyLogout(t *testing.T) {
	routes := []struct{ service, path string }{
		{"booking", "/api/v1/admin/services"},
		{"consultation", "/api/v1/consultations"},
		{"ambulance", "/api/v1/admin/fleets"},
		{"payment", "/api/v1/admin/ledger-entries"},
		{"reporting", "/api/v1/admin/metrics"},
	}
	for _, route := range routes {
		expectResponse(t, http.MethodGet, f.urls[route.service]+route.path, f.admin.AccessToken, "", nil, http.StatusOK)
	}
	expectResponse(t, http.MethodPost, f.urls["identity"]+"/api/v1/auth/logout", f.admin.AccessToken, "", nil, http.StatusOK)
	for _, route := range routes {
		expectResponse(t, http.MethodGet, f.urls[route.service]+route.path, f.admin.AccessToken, "", nil, http.StatusUnauthorized)
	}
}
