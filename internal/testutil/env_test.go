package testutil

import (
	"context"
	"net/url"
	"strings"
	"testing"
)

func TestBackendPathsAndContainerSharedSetup(t *testing.T) {
	root := BackendRoot()
	if root == "" || MigrationsDir() == "" {
		t.Fatalf("expected non-empty backend paths")
	}
	loadBackendDotEnv()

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
	redisDB8 := strings.TrimRight(env.RedisURL, "/") + "/8"
	shared := setupSharedEnv(t, env.DatabaseURL, redisDB8)
	if shared.PGPool == nil || shared.RedisClient == nil {
		t.Fatalf("expected non-nil shared clients")
	}
	if err := shared.PGPool.Ping(context.Background()); err != nil {
		t.Fatalf("shared pool ping error: %v", err)
	}
}
