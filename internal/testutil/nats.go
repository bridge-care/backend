package testutil

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

const natsPort = "4222/tcp"

type NATSServer struct {
	URL       string
	container testcontainers.Container
}

func StartNATS(t *testing.T) *NATSServer {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve nats port error: %v", err)
	}
	address := netip.MustParseAddrPort(listener.Addr().String())
	if err := listener.Close(); err != nil {
		t.Fatalf("release nats port error: %v", err)
	}

	ctr, err := testcontainers.Run(
		ctx,
		"nats:2.15.4-alpine",
		testcontainers.WithExposedPorts(natsPort),
		testcontainers.WithHostConfigModifier(func(hostConfig *container.HostConfig) {
			hostConfig.PortBindings = network.PortMap{
				network.MustParsePort(natsPort): {{HostIP: address.Addr(), HostPort: strconv.Itoa(int(address.Port()))}},
			}
		}),
		testcontainers.WithCmd("-js", "-sd", "/data"),
		testcontainers.WithWaitStrategy(wait.ForLog("Server is ready")),
	)
	if err != nil {
		t.Fatalf("start nats testcontainer error: %v", err)
	}
	t.Cleanup(func() {
		_ = testcontainers.TerminateContainer(ctr)
	})
	return &NATSServer{URL: fmt.Sprintf("nats://%s", address), container: ctr}
}

func (s *NATSServer) Stop(t *testing.T) {
	t.Helper()
	timeout := 10 * time.Second
	if err := s.container.Stop(context.Background(), &timeout); err != nil {
		t.Fatalf("stop nats container error: %v", err)
	}
}

func (s *NATSServer) Start(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := s.container.Start(ctx); err != nil {
		t.Fatalf("restart nats container error: %v", err)
	}
}
