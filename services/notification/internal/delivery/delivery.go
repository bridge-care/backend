package notification

import (
	"context"
	"errors"
	"html"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bridge-care/backend/internal/platform/ordersaga"
	notification "github.com/bridge-care/backend/services/notification/internal/transport"
)

type Sender interface {
	Configured(channel string) bool
	SendEmail(context.Context, string, string, string) error
	SendDevice(context.Context, string, string, string, map[string]string) error
}

type Worker struct {
	pool        *pgxpool.Pool
	sender      Sender
	pushTimeout time.Duration
}

func NewWorker(pool *pgxpool.Pool, sender Sender) *Worker {
	return &Worker{pool: pool, sender: sender, pushTimeout: 10 * time.Second}
}

type delivery struct {
	id, claim, ref      uuid.UUID
	kind, name, channel string
	pushAfter           *uuid.UUID
}

func (w *Worker) Run(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		worked, err := w.DeliverNext(ctx)
		if err != nil && ctx.Err() == nil {
			slog.Error("notification_delivery_worker_failed")
		}
		if !worked || err != nil {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}
}

func (w *Worker) DeliverNext(ctx context.Context) (bool, error) {
	started := time.Now()
	d, err := w.claim(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	sendCtx, cancel := context.WithDeadline(ctx, started.Add(35*time.Second))
	defer cancel()
	sendErr := w.send(sendCtx, d)
	finish, cancelFinish := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancelFinish()
	return true, w.finish(finish, d, sendErr)
}

func (w *Worker) claim(ctx context.Context) (delivery, error) {
	d := delivery{claim: uuid.New()}
	err := w.pool.QueryRow(ctx, `WITH due AS (
  SELECT id FROM notification_deliveries WHERE status='PENDING' AND next_attempt_at<=clock_timestamp()
  AND (claim_until IS NULL OR claim_until<=clock_timestamp()) ORDER BY next_attempt_at,id LIMIT 1 FOR UPDATE SKIP LOCKED
 ) UPDATE notification_deliveries n SET claim_id=$1,claim_until=clock_timestamp()+interval '45 seconds'
 FROM due WHERE n.id=due.id RETURNING n.id,n.order_ref,n.order_type,n.event_name,n.channel,n.push_after`, d.claim).Scan(&d.id, &d.ref, &d.kind, &d.name, &d.channel, &d.pushAfter)
	return d, err
}

func (w *Worker) send(ctx context.Context, d delivery) error {
	if !w.sender.Configured(d.channel) {
		return notification.ErrSkipped
	}
	var user uuid.UUID
	var code string
	var email *string
	var active *bool
	var superseded bool
	checkRefund := d.name == ordersaga.Settled || d.name == "CONFIRMED" || d.name == "PAID_WAITING_DOCTOR"
	err := w.pool.QueryRow(ctx, `SELECT o.patient_id,o.order_code,u.email,u.is_active,
 CASE WHEN $3::boolean THEN EXISTS (
  SELECT 1 FROM notification_deliveries r WHERE r.order_type=o.order_type AND r.order_ref=o.order_ref AND r.event_name=$4
 ) ELSE false END FROM notification_orders o
 LEFT JOIN notification_users u ON u.id=o.patient_id WHERE o.order_type=$1 AND o.order_ref=$2`, d.kind, d.ref, checkRefund, ordersaga.Refunded).Scan(&user, &code, &email, &active, &superseded)
	if err != nil {
		return err
	}
	if superseded {
		return notification.ErrSkipped
	}
	if active == nil {
		return errContactNotReady
	}
	if !*active {
		return notification.ErrSkipped
	}
	action := orderMessages[d.kind][d.name]
	switch d.name {
	case ordersaga.Settled:
		action = "Pembayaran diterima"
	case ordersaga.Refunded:
		action = "Pengembalian dana selesai"
	}
	if action == "" {
		return errors.New("notification event has no message")
	}
	const subject = "Kabar pesanan Bridge Care"
	body := action + " untuk pesanan " + code + "."
	if d.channel == "FCM" {
		return w.sendPush(ctx, d, user, subject, body)
	}
	if *email == "" {
		return notification.ErrSkipped
	}
	return w.sender.SendEmail(ctx, *email, subject, "<p>"+html.EscapeString(body)+"</p>")
}

func (w *Worker) finish(ctx context.Context, d delivery, sendErr error) error {
	status := "SENT"
	advance := 1
	var after *uuid.UUID
	failure := sendErr
	var continuation *pushContinuation
	switch {
	case errors.As(sendErr, &continuation):
		status, advance, after, failure = "PENDING", 0, continuation.after, continuation.failure
	case sendErr == notification.ErrSkipped:
		status = "SKIPPED"
	case sendErr != nil:
		status = "PENDING"
	}
	attempt := -1
	reason := ""
	if status == "PENDING" && failure != nil {
		reason = deliveryFailureReason(d.channel, failure)
	}
	err := pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) error {
		var final string
		err := tx.QueryRow(ctx, `UPDATE notification_deliveries SET attempts=attempts+$5::int,claim_id=NULL,claim_until=NULL,push_after=$4,
   status=CASE WHEN $3='PENDING' AND $5::int=1 AND attempts>=7 THEN 'FAILED' ELSE $3 END,
   next_attempt_at=clock_timestamp()+CASE WHEN $5::int=0 AND $6='' THEN interval '0 seconds'
       ELSE LEAST(300, 2 << LEAST(attempts,8))*interval '1 second' END
   WHERE id=$1 AND claim_id=$2 RETURNING status,attempts`, d.id, d.claim, status, after, advance, reason).Scan(&final, &attempt)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil || final == "PENDING" {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO notification_logs (channel,recipient,title,content,status,error_reason) VALUES ($1,'[redacted]','','',$2,$3)`, d.channel, final, reason)
		return err
	})
	if reason != "" && err == nil && attempt >= 0 {
		if advance == 0 {
			attempt++
		}
		slog.ErrorContext(ctx, "notification_delivery_failed", "delivery_id", d.id.String(), "channel", d.channel, "attempt", attempt, "cause", reason)
	}
	return err
}
