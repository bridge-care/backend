package identitycopy

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

var ErrNotReady = errors.New("identity data is temporarily unavailable")

func WaitForRow(ctx context.Context, read func(context.Context) error) error {
	waitCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	retry := time.NewTicker(50 * time.Millisecond)
	defer retry.Stop()
	for waitCtx.Err() == nil {
		err := read(waitCtx)
		if !errors.Is(err, pgx.ErrNoRows) {
			if waitCtx.Err() != nil && errors.Is(err, waitCtx.Err()) {
				break
			}
			return err
		}
		select {
		case <-waitCtx.Done():
		case <-retry.C:
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return ErrNotReady
}
