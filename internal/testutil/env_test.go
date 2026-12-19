package testutil

import (
	"net/url"
	"strings"
	"testing"
)

func TestBackendPathsAndContainerSetup(t *testing.T) {
	root := BackendRoot()
	if root == "" || MigrationsDir() == "" {
		t.Fatalf("expected non-empty backend paths")
	}

	env := SetupTestEnv(t)
	if env.PGPool == nil || env.RedisClient == nil {
		t.Fatalf("expected non-nil postgres pool and redis client")
	}
	env.ResetState(t)

	parsedDB, err := url.Parse(env.DatabaseURL)
	if err != nil {
		t.Fatalf("parse db url error: %v", err)
	}
	if !strings.Contains(parsedDB.Path, "bridgecare_test") {
		t.Fatalf("unexpected db path: %s", parsedDB.Path)
	}

	envAgain := SetupTestEnv(t)
	if envAgain.PGPool != env.PGPool || envAgain.DatabaseURL != env.DatabaseURL {
		t.Fatalf("expected SetupTestEnv to reuse shared package container")
	}
}
