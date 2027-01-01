package identitycopy_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/bridge-care/backend/internal/platform/identitycopy"
)

func TestWaitForRowDoesNotRetryDatabaseErrors(t *testing.T) {
	want := errors.New("database unavailable")
	calls := 0
	err := identitycopy.WaitForRow(t.Context(), func(context.Context) error {
		calls++
		return want
	})
	if !errors.Is(err, want) || calls != 1 {
		t.Fatalf("expected original database error after one read, got %v after %d reads", err, calls)
	}
}

func TestWaitForRowStopsWhenCallerCancels(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	err := identitycopy.WaitForRow(ctx, func(context.Context) error {
		calls++
		cancel()
		return pgx.ErrNoRows
	})
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("expected caller cancellation after one read, got %v after %d reads", err, calls)
	}
}
