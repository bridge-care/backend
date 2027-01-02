package e2e_test

import (
	"io"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/moby/moby/api/types/container"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/internal/testutil/sagatest"
)

func TestAmbulanceServiceImage(t *testing.T) {
	image := os.Getenv("AMBULANCE_VERIFY_IMAGE")
	if image == "" {
		t.Skip("set AMBULANCE_VERIFY_IMAGE to a locally built ambulance image (Linux Docker host network)")
	}
	infra := testutil.SetupTestEnv(t)
	pool, dsn := testutil.CreateDatabase(t, infra, "ambulance_image")
	nats := testutil.StartNATS(t)
	ports := reserveServicePorts(t)
	env := map[string]string{
		"APP_ENV": "production", "HTTP_HOST": "127.0.0.1", "HTTP_PORT": ports[0], "DATABASE_URL": dsn,
		"NATS_URL": nats.URL, "REDIS_URL": infra.RedisURL,
		"IDENTITY_JWKS_URL": "http://127.0.0.1:" + ports[1] + "/.well-known/jwks.json",
		"PAYMENT_GRPC_ADDR": "127.0.0.1:" + ports[2], "PAYMENT_AMBULANCE_TOKEN": "image-ambulance",
	}
	ctr, err := testcontainers.Run(t.Context(), image,
		testcontainers.WithHostConfigModifier(func(cfg *container.HostConfig) { cfg.NetworkMode = "host" }),
		testcontainers.WithEnv(env), testcontainers.WithWaitStrategy(wait.ForHealthCheck().WithStartupTimeout(time.Minute)))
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
	state, err := ctr.Inspect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if state.Config.User != "app" || state.State.Health.Status != "healthy" {
		t.Fatalf("user=%s http=%s", state.Config.User, state.State.Health.Status)
	}
	var fleet uuid.UUID
	if err := pool.QueryRow(t.Context(), `INSERT INTO ambulance_fleets (vehicle_plate_number,model_name,driver_id) VALUES ('B 1122 EM','Image fleet',$1) RETURNING id`, uuid.New()).Scan(&fleet); err != nil {
		t.Fatal(err)
	}
	republish := func(target string) {
		exit, output, err := ctr.Exec(t.Context(), []string{"/bin/service", "republish", target})
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(output)
		if err != nil || exit != 0 {
			t.Fatalf("republish %s: exit=%d error=%v output=%q", target, exit, err, data)
		}
	}
	sagatest.CheckAmbulanceOrderRepublish(t, pool, func() { republish("orders") })
	republish("fleets")
	var snapshots int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM outbox WHERE source='ambulance' AND name='fleet_changed' AND aggregate_id=$1`, fleet.String()).Scan(&snapshots); err != nil || snapshots != 2 {
		t.Fatalf("expected trigger and republish snapshots, got %d: %v", snapshots, err)
	}
	t.Logf("image=%s user=%s http=%s; republish orders and fleets executed", image, state.Config.User, state.State.Health.Status)
}
