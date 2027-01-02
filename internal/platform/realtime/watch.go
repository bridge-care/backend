package realtime

import (
	"context"
	"log/slog"
	"time"
)

const ConnectionCheckInterval = 10 * time.Second

func WaitUntilEnded(ctx context.Context, interval time.Duration, ended func(context.Context) (bool, error)) bool {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
		}
		checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		done, err := ended(checkCtx)
		cancel()
		if err != nil {
			if ctx.Err() == nil {
				slog.WarnContext(ctx, "websocket_connection_check_failed", "error", err)
			}
			continue
		}
		if done {
			return true
		}
	}
}
