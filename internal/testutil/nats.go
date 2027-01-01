package testutil

import (
	"context"
	"net"
	"testing"
	"time"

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
		t.Fatal(err)
	}
	address := listener.Addr().String()
	_, port, err := net.SplitHostPort(address)
	closeErr := listener.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("reserve NATS port: %v %v", err, closeErr)
	}
	ctr, err := testcontainers.Run(
		ctx,
		"nats:2.15.4-alpine",
		testcontainers.WithExposedPorts(natsPort),
		loopbackPort(natsPort, port),
		testContainerLabels(),
		testcontainers.WithCmd("-js", "-sd", "/data"),
		testcontainers.WithWaitStrategy(wait.ForLog("Server is ready")),
	)
	registerContainerCleanup(t, ctr)
	if err != nil {
		t.Fatalf("start nats testcontainer error: %v", err)
	}
	return &NATSServer{URL: "nats://" + address, container: ctr}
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
