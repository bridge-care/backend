package swagger

import (
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/go-openapi/jsonpointer"
	"go.yaml.in/yaml/v3"
)

func TestOpenAPIContract(t *testing.T) {
	raw, err := os.ReadFile("../../../docs/openapi/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if got := doc["openapi"]; got != "3.1.0" {
		t.Errorf("OpenAPI version = %v, want 3.1.0", got)
	}
	paths, ok := doc["paths"].(map[string]any)
	if !ok {
		t.Fatal("missing OpenAPI paths map")
	}
	for _, path := range []string{
		"/api/v1/health",
		"/api/v1/auth/login",
		"/api/v1/bookings",
		"/api/v1/payments/midtrans-webhook",
		"/api/v1/doctors/{id}/schedules",
		"/api/v1/doctors/me/schedules",
		"/api/v1/consultations",
		"/api/v1/consultations/{id}/end",
		"/api/v1/consultations/{id}/summary",
		"/api/v1/consultations/{id}/ice-servers",
		"/api/v1/uploads/{id}",
		"/ws/consultations",
		"/api/v1/ambulance/requests",
		"/api/v1/ambulance/fleets",
		"/api/v1/ambulance/ws-ticket",
		"/ws/ambulance",
		"/api/v1/admin/providers",
		"/api/v1/admin/services",
		"/api/v1/admin/fleets",
		"/api/v1/admin/ledger-entries",
		"/api/v1/admin/refunds",
		"/api/v1/admin/metrics",
		"/api/v1/admin/audit-logs",
	} {
		if paths[path] == nil {
			t.Errorf("missing required path %s", path)
		}
	}
	if _, ok := paths["/api/v1/payments/snap-token"]; ok {
		t.Error("removed path /api/v1/payments/snap-token is present")
	}

	count := 0
	var walk func(any)
	walk = func(value any) {
		switch node := value.(type) {
		case map[string]any:
			for key, child := range node {
				if key == "$ref" {
					count++
					if ref, ok := child.(string); ok {
						checkOpenAPIReference(t, doc, ref)
					} else {
						t.Errorf("invalid $ref: %v", child)
					}
				}
				walk(child)
			}
		case []any:
			for _, child := range node {
				walk(child)
			}
		case map[any]any:
			t.Error("OpenAPI mapping keys must be strings")
		}
	}
	walk(doc)
	if count == 0 {
		t.Error("missing $ref references")
	}
}

func checkOpenAPIReference(t *testing.T, doc map[string]any, ref string) {
	t.Helper()
	fragment, ok := strings.CutPrefix(ref, "#/")
	if !ok {
		t.Errorf("expected a local JSON Pointer $ref, got %q", ref)
		return
	}
	decoded, err := url.PathUnescape("/" + fragment)
	if err != nil {
		t.Errorf("invalid $ref %q: %v", ref, err)
		return
	}
	pointer, err := jsonpointer.New(decoded)
	if err != nil {
		t.Errorf("invalid $ref %q: %v", ref, err)
		return
	}
	if target, _, err := pointer.Get(doc); err != nil || target == nil {
		t.Errorf("unresolved $ref %q: %v", ref, err)
	}
}
