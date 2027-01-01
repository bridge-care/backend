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
	pattern := regexp.MustCompile(`(?i)\b(?:users|user_profiles|healthcare_providers|uploaded_files)\b`)
	sources := os.DirFS(testutil.BackendRoot())
	for _, domain := range []string{"booking", "consultation", "ambulance"} {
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
