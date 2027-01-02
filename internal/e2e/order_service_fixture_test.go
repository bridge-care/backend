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

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bridge-care/backend/internal/testutil"
)

const fixtureWebhookKey = "test-webhook-key"

var fixtureHTTPClient = &http.Client{Timeout: 25 * time.Second}

type orderServiceFixture struct {
	owner        *testutil.TestEnv
	payment      *pgxpool.Pool
	apiURL       string
	paymentURL   string
	startPayment func() func()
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
