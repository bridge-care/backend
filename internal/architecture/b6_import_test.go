package architecture

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/bridge-care/backend/internal/testutil"
)

func TestServiceImportBoundaries(t *testing.T) {
	const prefix = "github.com/bridge-care/backend/services/"
	sources := os.DirFS(testutil.BackendRoot())
	for _, root := range []string{"services", "internal/platform", "internal/contracts"} {
		err := fs.WalkDir(sources, root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") {
				return nil
			}
			source, err := fs.ReadFile(sources, path)
			if err != nil {
				return err
			}
			f, err := parser.ParseFile(token.NewFileSet(), path, source, parser.ImportsOnly)
			if err != nil {
				return err
			}
			for _, imp := range f.Imports {
				imported, err := strconv.Unquote(imp.Path.Value)
				if err != nil {
					return err
				}
				if (strings.HasPrefix(path, "services/ambulance/") || strings.HasPrefix(path, "services/consultation/") || strings.HasPrefix(path, "services/booking/") || strings.HasPrefix(path, "services/identity/")) && strings.HasPrefix(imported, "github.com/bridge-care/backend/internal/domain/") {
					t.Errorf("%s imports %s", path, imported)
				}
				if service, ok := strings.CutPrefix(imported, prefix); ok && (root != "services" || strings.Split(path, "/")[1] != strings.Split(service, "/")[0]) {
					t.Errorf("%s imports %s", path, imported)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
