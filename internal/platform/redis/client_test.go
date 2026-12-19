package redis

import (
	"context"
	"testing"
)

func TestNewRedisClientErrorBranches(t *testing.T) {
	if _, err := NewRedisClient(context.Background(), "not-a-valid-url://"); err == nil {
		t.Fatal("expected parse error for invalid redis url")
	}
	if _, err := NewRedisClient(context.Background(), "redis://127.0.0.1:1/0"); err == nil {
		t.Fatal("expected ping error for unreachable redis port")
	}
}
