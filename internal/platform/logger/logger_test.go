package logger

import (
	"context"
	"testing"
)

func TestLoggerSetupAndContextHelpers(t *testing.T) {
	lDev := Setup("development")
	if lDev == nil {
		t.Fatal("expected non-nil dev logger")
	}
	lProd := Setup("production")
	if lProd == nil {
		t.Fatal("expected non-nil prod logger")
	}

	ctx := context.Background()
	if GetRequestID(ctx) != "" || GetUserID(ctx) != "" {
		t.Fatal("expected empty context values initially")
	}

	ctx = WithRequestID(ctx, "req-xyz")
	ctx = WithUserID(ctx, "user-abc")
	if GetRequestID(ctx) != "req-xyz" || GetUserID(ctx) != "user-abc" {
		t.Fatal("expected stored request and user IDs in context")
	}

	ctxLogger := FromContext(ctx)
	if ctxLogger == nil {
		t.Fatal("expected non-nil contextual logger")
	}
	Info("test info", "k", "v")
	Warn("test warn", "k", "v")
	Error("test error", "k", "v")
	Debug("test debug", "k", "v")
}
