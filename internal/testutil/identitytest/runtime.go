package identitytest

import (
	"testing"

	"github.com/bridge-care/backend/internal/platform/identitycopy"
	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/internal/testutil/eventtest"
)

func StartRelay(t *testing.T, env *testutil.TestEnv) {
	t.Helper()
	stop, err := eventtest.Start(t.Context(), env.PGPool, "", identitycopy.Subscriptions()...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
}
