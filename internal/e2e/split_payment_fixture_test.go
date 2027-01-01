package e2e_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/services/identity/auth"
)

const fixturePassword = "E2ETestPass123!"
const fixtureWebhookKey = "test-webhook-key"
const fixturePatientEmail = "sarah.santoso@bridgecare.id"
const fixtureAdminEmail = "admin@bridgecare.id"

var fixtureHTTPClient = &http.Client{Timeout: 25 * time.Second}

type splitPaymentFixture struct {
	mono         *testutil.TestEnv
	payment      *pgxpool.Pool
	apiURL       string
	paymentURL   string
	startPayment func() func()
}

func setupSplitPayment(t *testing.T) splitPaymentFixture {
	t.Helper()
	t.Setenv("USER_DEFAULT_PASSWORD", fixturePassword)
	mono := testutil.SetupTestEnv(t)
	if err := database.SeedAll(t.Context(), mono.PGPool); err != nil {
		t.Fatal(err)
	}
	testutil.CopyIdentityFixtures(t, mono)
	paymentDB, dsn := testutil.CreateDatabase(t, mono, "p_"+uuid.New().String()[:8])
	nats := testutil.StartNATS(t)
	dir := t.TempDir()
	root := testutil.BackendRoot()
	for _, path := range []string{"migrations", "services/payment/migrations"} {
		if err := os.CopyFS(filepath.Join(dir, path), os.DirFS(filepath.Join(root, path))); err != nil {
			t.Fatal(err)
		}
	}
	apiBinary := buildServiceBinary(t, dir, "api", "./cmd/api")
	paymentBinary := buildServiceBinary(t, dir, "payment", "./services/payment/cmd")
	ports := reserveServicePorts(t)
	apiURL, paymentURL := "http://127.0.0.1:"+ports[0], "http://127.0.0.1:"+ports[1]
	common := []string{"APP_ENV=test", "HTTP_HOST=127.0.0.1", "NATS_URL=" + nats.URL, "REDIS_URL=" + mono.RedisURL,
		"PAYMENT_BOOKING_TOKEN=booking-token", "PAYMENT_CONSULTATION_TOKEN=consultation-token", "PAYMENT_AMBULANCE_TOKEN=ambulance-token"}
	apiEnv := append(append([]string{}, common...), "DATABASE_URL="+mono.DatabaseURL, "HTTP_PORT="+ports[0], "PAYMENT_GRPC_ADDR=127.0.0.1:"+ports[2])
	paymentEnv := append(append([]string{}, common...), "DATABASE_URL="+dsn, "HTTP_PORT="+ports[1], "PAYMENT_GRPC_PORT="+ports[2],
		"IDENTITY_JWKS_URL="+apiURL+"/.well-known/jwks.json", "MIDTRANS_SERVER_KEY="+fixtureWebhookKey)
	startServiceProcess(t, apiBinary, dir, apiURL, apiEnv)
	return splitPaymentFixture{mono: mono, payment: paymentDB, apiURL: apiURL, paymentURL: paymentURL, startPayment: func() func() {
		t.Helper()
		return startServiceProcess(t, paymentBinary, dir, paymentURL, paymentEnv)
	}}
}

func buildServiceBinary(t *testing.T, dir, name, pkg string) string {
	t.Helper()
	binary := filepath.Join(dir, name)
	build := exec.CommandContext(t.Context(), "go", "build", "-p", "1", "-o", binary, pkg)
	build.Dir = testutil.BackendRoot()
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v\n%s", name, err, out)
	}
	return binary
}

func reserveServicePorts(t *testing.T) [3]string {
	t.Helper()
	var ports [3]string
	for i := range ports {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = listener.Close() }()
		_, ports[i], err = net.SplitHostPort(listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
	}
	return ports
}

func startServiceProcess(t *testing.T, binary, dir, baseURL string, env []string) func() {
	t.Helper()
	logFile, err := os.CreateTemp(dir, "process-*.log")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = logFile.Close()
		if t.Failed() {
			data, _ := os.ReadFile(logFile.Name())
			t.Logf("%s: %s", filepath.Base(binary), data)
		}
	})
	cmd := exec.CommandContext(context.Background(), binary)
	cmd.Dir, cmd.Env = dir, env
	cmd.Stdout, cmd.Stderr = logFile, logFile
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var exitErr error
	go func() { exitErr = cmd.Wait(); close(done) }()
	stop := sync.OnceFunc(func() {
		if err := cmd.Process.Signal(os.Interrupt); err != nil && !errors.Is(err, os.ErrProcessDone) {
			t.Error(err)
		}
		select {
		case <-done:
			if exitErr != nil {
				t.Error(exitErr)
			}
		case <-time.After(20 * time.Second):
			_ = cmd.Process.Kill()
			<-done
			t.Errorf("%s did not stop gracefully", filepath.Base(binary))
		}
	})
	t.Cleanup(stop)
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		select {
		case <-done:
			return false, fmt.Errorf("%s exited before health: %v", filepath.Base(binary), exitErr)
		default:
		}
		status, _, err := sendServiceRequest(ctx, http.MethodGet, baseURL+"/api/v1/health", "", "", nil)
		return err == nil && status == http.StatusOK, nil
	})
	return stop
}

func sendServiceRequest(ctx context.Context, method, uri, bearer, key string, body any) (int, []byte, error) {
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			return 0, nil, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, uri, &buf)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	res, err := fixtureHTTPClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = res.Body.Close() }()
	data, err := io.ReadAll(res.Body)
	return res.StatusCode, data, err
}

func expectResponse(t *testing.T, method, uri, bearer, key string, body any, status int) []byte {
	t.Helper()
	got, data, err := sendServiceRequest(t.Context(), method, uri, bearer, key, body)
	if err != nil || got != status {
		t.Fatalf("%s %s: status %d want %d: %s (%v)", method, uri, got, status, data, err)
	}
	return data
}

func decodeResponseData[T any](t *testing.T, data []byte) T {
	t.Helper()
	var response struct {
		Data T `json:"data"`
	}
	if err := json.Unmarshal(data, &response); err != nil {
		t.Fatal(err)
	}
	return response.Data
}

func (f splitPaymentFixture) login(t *testing.T, email string) string {
	t.Helper()
	data := expectResponse(t, http.MethodPost, f.apiURL+"/api/v1/auth/login", "", "", auth.LoginRequest{Email: email, Password: fixturePassword}, http.StatusOK)
	access := decodeResponseData[auth.LoginResponse](t, data).AccessToken
	if access == "" {
		t.Fatal("login did not return an access token")
	}
	return access
}
