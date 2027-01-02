package e2e

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/bridge-care/backend/internal/testutil"
)

func TestStandaloneServiceImages(t *testing.T) {
	if os.Getenv("SERVICE_IMAGES_VERIFY") != "1" {
		t.Skip("set SERVICE_IMAGES_VERIFY=1 after building both verification images (Linux Docker host network)")
	}
	mono := testutil.SetupIsolatedTestEnv(t)
	nats := testutil.StartNATS(t)
	ctx := t.Context()
	for _, tc := range []struct{ name, port string }{{"notification", "28489"}, {"reporting", "28490"}} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := mono.PGPool.Exec(ctx, "CREATE DATABASE smoke_"+tc.name); err != nil {
				t.Fatal(err)
			}
			db, err := url.Parse(mono.DatabaseURL)
			if err != nil {
				t.Fatal("invalid test database URL")
			}
			db.Path = "/smoke_" + tc.name
			env := map[string]string{"APP_ENV": "production", "HTTP_HOST": "127.0.0.1", "HTTP_PORT": tc.port,
				"DATABASE_URL": db.String(), "NATS_URL": nats.URL, "REDIS_URL": mono.RedisURL,
				"IDENTITY_JWKS_URL": "http://127.0.0.1:28480/.well-known/jwks.json", "SMTP_HOST": "", "FIREBASE_CREDENTIALS_FILE": "", "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": ""}
			verifyServiceFromRoot(t, tc.name, env, mono.DatabaseURL)
			ctr, err := testcontainers.Run(ctx, "bridgecare-"+tc.name+":verify",
				testcontainers.WithHostConfigModifier(func(cfg *container.HostConfig) { cfg.NetworkMode = "host" }),
				testcontainers.WithConfigModifier(func(cfg *container.Config) { cfg.WorkingDir = "/" }),
				testcontainers.WithEnv(env),
				testcontainers.WithWaitStrategy(wait.ForHealthCheck().WithStartupTimeout(time.Minute)),
			)
			if ctr != nil {
				t.Cleanup(func() {
					if err := testcontainers.TerminateContainer(ctr); err != nil {
						t.Error(err)
					}
				})
			}
			if err != nil {
				t.Fatal(err)
			}
			result, err := ctr.Inspect(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if result.Config.User != "app" || result.State.Health.Status != "healthy" {
				t.Fatalf("user=%s health=%s", result.Config.User, result.State.Health.Status)
			}
		})
	}
}

func verifyServiceFromRoot(t *testing.T, name string, env map[string]string, monolithURL string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	binary := filepath.Join(t.TempDir(), "service")
	build := exec.CommandContext(ctx, "go", "build", "-o", binary, "./services/"+name+"/cmd")
	build.Dir = testutil.BackendRoot()
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build service: %v: %s", err, output)
	}
	command := func(dsn string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, binary)
		cmd.Dir = build.Dir
		cmd.Env = os.Environ()
		for key, value := range env {
			if key != "DATABASE_URL" {
				cmd.Env = append(cmd.Env, key+"="+value)
			}
		}
		cmd.Env = append(cmd.Env, "DATABASE_URL="+dsn)
		return cmd
	}
	wrong := command(monolithURL)
	output, err := wrong.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(string(output), "unrecognized migration history") {
		t.Fatalf("wrong database did not produce a history rejection: %v", err)
	}
	if strings.Contains(string(output), monolithURL) {
		t.Fatal("startup log exposed DATABASE_URL")
	}
	if name == "notification" && !strings.Contains(string(output), "SMTP_HOST is not configured") {
		t.Fatal("missing warning about disabled SMTP")
	}
	cmd := command(env["DATABASE_URL"])
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	testutil.WaitIdentity(t, func(requestCtx context.Context) (bool, error) {
		req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, "http://127.0.0.1:"+env["HTTP_PORT"]+"/api/v1/health", nil)
		if err != nil {
			return false, err
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return false, nil
		}
		_ = res.Body.Close()
		return res.StatusCode == http.StatusOK, nil
	})
}
