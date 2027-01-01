package payment

import (
	"bytes"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/servicehost"
)

func TestHTTPHealthFailsWhenGRPCListenerExits(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	stopped := make(chan struct{})
	module := New(nil, nil, &config.Config{}, nil)
	if module.Checks["grpc"] == nil {
		t.Fatal("payment module does not register the gRPC health check")
	}
	module.Checks["grpc"] = grpcListenerCheck(stopped)
	module.Routes = nil
	router := servicehost.Router(module, false, nil)
	stop := serveGRPC(listener, config.PaymentTokens{}, nil, stopped)
	t.Cleanup(stop)
	assertHealth := func(want int) {
		t.Helper()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, servicehost.HealthPath, nil))
		if rec.Code != want || want == http.StatusServiceUnavailable && !bytes.Contains(rec.Body.Bytes(), []byte(`"grpc":"down"`)) {
			t.Fatalf("health=%d want=%d: %s", rec.Code, want, rec.Body)
		}
	}
	assertHealth(http.StatusOK)
	if err := listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("gRPC did not report listener exit")
	}
	assertHealth(http.StatusServiceUnavailable)
}
