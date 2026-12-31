package tracing

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace/noop"
)

func TestSetupExportsSpans(t *testing.T) {
	t.Cleanup(func() { otel.SetTracerProvider(noop.NewTracerProvider()) })
	received := make(chan string, 1)
	collector := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		received <- r.URL.Path
	}))
	defer collector.Close()

	shutdown, err := Setup(t.Context(), "payment", collector.URL+"/v1/traces")
	if err != nil {
		t.Fatalf("setup tracing error: %v", err)
	}
	_, span := otel.Tracer("test").Start(t.Context(), "sample")
	span.End()
	if err := shutdown(t.Context()); err != nil {
		t.Fatalf("shutdown tracing error: %v", err)
	}
	if path := <-received; path != "/v1/traces" {
		t.Fatalf("unexpected export path %q", path)
	}
}

func TestSetupWithoutEndpoint(t *testing.T) {
	shutdown, err := Setup(t.Context(), "payment", "")
	if err != nil {
		t.Fatalf("setup tracing error: %v", err)
	}
	if err := shutdown(t.Context()); err != nil {
		t.Fatalf("shutdown tracing error: %v", err)
	}
}
