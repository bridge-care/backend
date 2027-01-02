package e2e_test

import (
	"os"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/bridge-care/backend/internal/testutil"
)

func TestConsultationServiceImage(t *testing.T) {
	image := os.Getenv("CONSULTATION_VERIFY_IMAGE")
	if image == "" {
		t.Skip("set CONSULTATION_VERIFY_IMAGE to a locally built consultation image (Linux Docker host network)")
	}
	base := testutil.SetupIsolatedTestEnv(t)
	_, dsn := testutil.CreateDatabase(t, base, "consultation_image")
	nats := testutil.StartNATS(t)
	ports := reserveServicePorts(t)
	env := map[string]string{
		"APP_ENV": "production", "HTTP_HOST": "127.0.0.1", "HTTP_PORT": ports[0], "DATABASE_URL": dsn,
		"NATS_URL": nats.URL, "REDIS_URL": base.RedisURL, "IDENTITY_JWKS_URL": "http://127.0.0.1:" + ports[1] + "/.well-known/jwks.json",
		"PAYMENT_GRPC_ADDR": "127.0.0.1:" + ports[2], "PAYMENT_CONSULTATION_TOKEN": "image-consultation",
	}
	ctr, err := testcontainers.Run(t.Context(), image,
		testcontainers.WithHostConfigModifier(func(cfg *container.HostConfig) { cfg.NetworkMode = "host" }),
		testcontainers.WithEnv(env), testcontainers.WithWaitStrategy(wait.ForHealthCheck().WithStartupTimeout(time.Minute)))
	t.Cleanup(func() {
		if err := testcontainers.TerminateContainer(ctr); err != nil {
			t.Error(err)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	state, err := ctr.Inspect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if state.Config.User != "app" || state.State.Health.Status != "healthy" {
		t.Fatalf("user=%s http=%s", state.Config.User, state.State.Health.Status)
	}
	t.Logf("image=%s user=%s http=%s", image, state.Config.User, state.State.Health.Status)
}
