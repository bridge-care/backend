package identitytest

import (
	"testing"

	"github.com/bridge-care/backend/internal/platform/identitycopy"
	"github.com/bridge-care/backend/internal/testutil"
)

func StartRelay(t *testing.T, env *testutil.TestEnv) {
	t.Helper()
	stop, err := identitycopy.Start(t.Context(), env.PGPool, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
}
