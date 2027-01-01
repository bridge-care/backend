package notification

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	notification "github.com/bridge-care/backend/services/notification/internal/transport"
)

const pushParallelism = 5

const pendingDevices = `FROM device_tokens t WHERE t.user_id=$1 AND t.is_active
 AND NOT EXISTS (SELECT 1 FROM notification_push_receipts r WHERE r.delivery_id=$2 AND r.device_id=t.id)`

type pushDevice struct {
	id    uuid.UUID
	token string
}

type pushContinuation struct {
	after   *uuid.UUID
	failure error
}

func (*pushContinuation) Error() string { return "push delivery needs another claim" }

func (w *Worker) sendPush(ctx context.Context, d delivery, user uuid.UUID, title, body string) error {
	rows, err := w.pool.Query(ctx, `SELECT t.id,t.fcm_token `+pendingDevices+`
 AND ($3::uuid IS NULL OR t.id>$3) ORDER BY t.id`, user, d.id, d.pushAfter)
	if err != nil {
		return err
	}
	devices, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (pushDevice, error) {
		var v pushDevice
		err := r.Scan(&v.id, &v.token)
		return v, err
	})
	if err != nil {
		return err
	}
	deadline, _ := ctx.Deadline()
	after := d.pushAfter
	var failures []error
	for len(devices) > 0 {
		if ctx.Err() != nil || time.Until(deadline) < w.pushTimeout+w.pushTimeout/10 {
			return continuePush(d, after, errors.Join(failures...))
		}
		n := min(pushParallelism, len(devices))
		failures = append(failures, w.sendPushBatch(ctx, d, devices[:n], title, body)...)
		last := devices[n-1].id
		after = &last
		devices = devices[n:]
	}
	if err := errors.Join(failures...); err != nil {
		return err
	}
	result := w.pushRoundResult(ctx, d, user)
	if ctx.Err() != nil {
		return continuePush(d, after, ctx.Err())
	}
	return result
}

func continuePush(d delivery, after *uuid.UUID, failure error) error {
	if after == d.pushAfter {
		return errors.Join(errors.New("push delivery made no progress"), failure)
	}
	return &pushContinuation{after: after, failure: failure}
}

func (w *Worker) sendPushBatch(ctx context.Context, d delivery, batch []pushDevice, title, body string) []error {
	var running sync.WaitGroup
	failures := make([]error, len(batch))
	for i, v := range batch {
		running.Go(func() { failures[i] = w.sendPushDevice(ctx, d, v, title, body) })
	}
	running.Wait()
	return failures
}

func (w *Worker) sendPushDevice(ctx context.Context, d delivery, v pushDevice, title, body string) error {
	sendCtx, cancel := context.WithTimeout(ctx, w.pushTimeout)
	err := w.sender.SendDevice(sendCtx, v.token, title, body, nil)
	cancel()
	if err != nil {
		return err
	}
	tag, err := w.pool.Exec(ctx, `INSERT INTO notification_push_receipts (delivery_id,device_id)
 SELECT id,$2 FROM notification_deliveries WHERE id=$1 AND claim_id=$3`, d.id, v.id, d.claim)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errors.New("notification claim expired")
	}
	return nil
}

func (w *Worker) pushRoundResult(ctx context.Context, d delivery, user uuid.UUID) error {
	var remaining, delivered bool
	err := w.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 `+pendingDevices+`),
 EXISTS (SELECT 1 FROM notification_push_receipts WHERE delivery_id=$2)`, user, d.id).Scan(&remaining, &delivered)
	if err != nil {
		return err
	}
	if remaining {
		return errors.New("push devices still need retry")
	}
	if !delivered {
		return notification.ErrSkipped
	}
	return nil
}
