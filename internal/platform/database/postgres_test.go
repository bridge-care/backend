package database

import (
	"context"
	"testing"
)

func TestNewPostgresPoolErrorBranches(t *testing.T) {
	if _, err := NewPostgresPool(context.Background(), "://invalid-dsn"); err == nil {
		t.Fatal("expected error parsing invalid postgres DSN")
	}
	if _, err := NewPostgresPool(context.Background(), "postgres://postgres:postgres@127.0.0.1:1/none?sslmode=disable&connect_timeout=1"); err == nil {
		t.Fatal("expected ping error for unreachable postgres")
	}
}
