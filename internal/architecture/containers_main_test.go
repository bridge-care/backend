package architecture_test

import (
	"os"
	"testing"

	"github.com/bridge-care/backend/internal/testutil"
)

func TestMain(m *testing.M) {
	os.Exit(testutil.Run(m))
}
