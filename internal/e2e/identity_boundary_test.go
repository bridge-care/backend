package e2e

import (
	"io/fs"
	"os"
	"path"
	"regexp"
	"strings"
	"testing"

	"github.com/bridge-care/backend/internal/testutil"
)

func TestDomainQueriesDoNotReadIdentityTables(t *testing.T) {
	assertDomainBoundary(t, []string{"booking", "consultation", "ambulance"}, `(?i)\b(?:users|user_profiles|healthcare_providers|uploaded_files)\b`)
}

func TestPaymentSagaDomainBoundaries(t *testing.T) {
	assertDomainBoundary(t, []string{"payment"}, `(?i)\b(?:home_care_bookings|consultations|ambulance_requests)\b`)
	assertDomainBoundary(t, []string{"booking", "consultation", "ambulance"}, `(?i)\b(?:FROM|JOIN|UPDATE|INTO)\s+(?:public\.)?(?:payments|payment_webhook_events|financial_ledger_entries)\b`)
}

func assertDomainBoundary(t *testing.T, domains []string, forbidden string) {
	t.Helper()
	pattern := regexp.MustCompile(forbidden)
	sources := os.DirFS(testutil.BackendRoot())
	for _, domain := range domains {
		files, err := fs.Glob(sources, path.Join("internal", "domain", domain, "*.go"))
		if err != nil || len(files) == 0 {
			t.Fatalf("list %s sources: %v", domain, err)
		}
		for _, file := range files {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			data, err := fs.ReadFile(sources, file)
			if err != nil {
				t.Fatal(err)
			}
			if match := pattern.Find(data); match != nil {
				t.Errorf("%s refers to an identity table: %s", file, match)
			}
		}
	}
}
