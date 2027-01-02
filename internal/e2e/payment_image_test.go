package e2e_test

import (
	"os"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	healthv1 "google.golang.org/grpc/health/grpc_health_v1"

	"github.com/bridge-care/backend/internal/testutil"
	paymentv1 "github.com/bridge-care/backend/proto/payment/v1"
)

func TestPaymentServiceImage(t *testing.T) {
	image := os.Getenv("PAYMENT_VERIFY_IMAGE")
	if image == "" {
		t.Skip("set PAYMENT_VERIFY_IMAGE to a locally built payment image (Linux Docker host network)")
	}
	mono := testutil.SetupIsolatedTestEnv(t)
	_, dsn := testutil.CreateDatabase(t, mono, "payment_image")
	nats := testutil.StartNATS(t)
	ports := reserveServicePorts(t)
	env := map[string]string{
		"APP_ENV": "production", "HTTP_HOST": "127.0.0.1", "HTTP_PORT": ports[0], "DATABASE_URL": dsn,
		"NATS_URL": nats.URL, "REDIS_URL": mono.RedisURL, "IDENTITY_JWKS_URL": "http://127.0.0.1:" + ports[2] + "/.well-known/jwks.json",
		"PAYMENT_GRPC_HOST": "127.0.0.1", "PAYMENT_GRPC_PORT": ports[1],
		"PAYMENT_BOOKING_TOKEN": "image-booking", "PAYMENT_CONSULTATION_TOKEN": "image-consultation", "PAYMENT_AMBULANCE_TOKEN": "image-ambulance",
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
	conn, err := grpc.NewClient("passthrough:///127.0.0.1:"+ports[1], grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	res, err := healthv1.NewHealthClient(conn).Check(t.Context(), &healthv1.HealthCheckRequest{Service: paymentv1.PaymentService_ServiceDesc.ServiceName})
	if err != nil || res.GetStatus() != healthv1.HealthCheckResponse_SERVING {
		t.Fatalf("grpc=%v: %v", res, err)
	}
	t.Logf("image=%s user=%s http=%s grpc=%s", image, state.Config.User, state.State.Health.Status, res.GetStatus())
}
