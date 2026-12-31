package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	relayLockID        int64 = 728391046
	relayPageSize            = 100
	relayPollInterval        = 500 * time.Millisecond
	relayRetryInterval       = 2 * time.Second
	cleanupInterval          = time.Hour
)

var ErrBrokerUnavailable = errors.New("event broker unavailable")

type Publisher interface {
	Publish(ctx context.Context, event Event, attempt int) error
}

type Relay struct {
	pool         *pgxpool.Pool
	publisher    Publisher
	pollInterval time.Duration
}

func NewRelay(pool *pgxpool.Pool, publisher Publisher) *Relay {
	return &Relay{pool: pool, publisher: publisher, pollInterval: relayPollInterval}
}

func (r *Relay) Run(ctx context.Context) {
	for ctx.Err() == nil {
		if err := r.runAsLeader(ctx); err != nil && ctx.Err() == nil {
			slog.Error("event_relay_interrupted", slog.String("error", err.Error()))
		}
		wait(ctx, relayRetryInterval)
	}
}

func (r *Relay) runAsLeader(ctx context.Context) error {
	conn, err := r.pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquire relay connection error: %w", err)
	}
	defer conn.Release()

	var leader bool
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", relayLockID).Scan(&leader); err != nil {
		return fmt.Errorf("acquire relay lock error: %w", err)
	}
	if !leader {
		return nil
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = conn.Conn().Close(closeCtx)
	}()

	lastCleanup := time.Time{}
	for ctx.Err() == nil {
		if time.Since(lastCleanup) >= cleanupInterval {
			if err := cleanup(ctx, conn); err != nil {
				return err
			}
			lastCleanup = time.Now()
		}
		count, err := r.publishPending(ctx, conn)
		if err != nil {
			return err
		}
		if count < relayPageSize {
			wait(ctx, r.pollInterval)
		}
	}
	return nil
}

type pendingEvent struct {
	event    Event
	attempts int
}

func (r *Relay) publishPending(ctx context.Context, conn *pgxpool.Conn) (int, error) {
	pending, err := fetchPending(ctx, conn)
	if err != nil {
		return 0, err
	}
	for _, item := range pending {
		attempt := item.attempts + 1
		publishErr := r.publisher.Publish(ctx, item.event, attempt)
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		if errors.Is(publishErr, ErrBrokerUnavailable) {
			return 0, publishErr
		}
		if publishErr != nil {
			if _, err := conn.Exec(ctx, `
				UPDATE outbox
				SET attempts = $2, last_error = $3, next_attempt_at = CURRENT_TIMESTAMP + $4::interval
				WHERE id = $1
			`, item.event.ID, attempt, publishErr.Error(), retryBackoff(attempt)); err != nil {
				return 0, fmt.Errorf("record publish failure error: %w", err)
			}
			level := slog.LevelWarn
			if attempt >= MaxAttempts {
				level = slog.LevelError
			}
			slog.Log(ctx, level, "event_publish_failed",
				slog.String("subject", item.event.Subject()),
				slog.String("event_id", item.event.ID.String()),
				slog.Int("attempt", attempt),
				slog.String("error", publishErr.Error()),
			)
			continue
		}
		if _, err := conn.Exec(ctx, `
			UPDATE outbox
			SET published_at = CURRENT_TIMESTAMP, attempts = $2, last_error = NULL
			WHERE id = $1
		`, item.event.ID, attempt); err != nil {
			return 0, fmt.Errorf("mark event published error: %w", err)
		}
	}
	return len(pending), nil
}

func fetchPending(ctx context.Context, conn *pgxpool.Conn) ([]pendingEvent, error) {
	rows, err := conn.Query(ctx, `
		SELECT id, seq, source, name, aggregate_id, payload, trace_context, occurred_at, attempts
		FROM outbox
		WHERE published_at IS NULL AND next_attempt_at <= CURRENT_TIMESTAMP
		ORDER BY seq
		LIMIT $1
	`, relayPageSize)
	if err != nil {
		return nil, fmt.Errorf("query pending events error: %w", err)
	}
	defer rows.Close()

	pending := make([]pendingEvent, 0)
	for rows.Next() {
		var item pendingEvent
		var payload, traceContext []byte
		e := &item.event
		if err := rows.Scan(&e.ID, &e.Version, &e.Source, &e.Name, &e.AggregateID, &payload, &traceContext, &e.OccurredAt, &item.attempts); err != nil {
			return nil, fmt.Errorf("scan pending event error: %w", err)
		}
		e.Data = payload
		if err := json.Unmarshal(traceContext, &e.TraceContext); err != nil {
			return nil, fmt.Errorf("decode trace context error: %w", err)
		}
		pending = append(pending, item)
	}
	return pending, rows.Err()
}

func cleanup(ctx context.Context, conn *pgxpool.Conn) error {
	var unpublished int64
	if err := conn.QueryRow(ctx, `
		WITH removed AS (
			DELETE FROM outbox WHERE source = 'identity' AND occurred_at < CURRENT_TIMESTAMP - INTERVAL '3 days'
			RETURNING published_at
		)
		SELECT COUNT(*) FROM removed WHERE published_at IS NULL
	`).Scan(&unpublished); err != nil {
		return fmt.Errorf("clean identity outbox error: %w", err)
	}
	if unpublished > 0 {
		slog.Warn("identity_outbox_expired_unpublished", slog.Int64("count", unpublished))
	}
	statements := []string{
		`DELETE FROM outbox WHERE source <> 'identity' AND published_at < CURRENT_TIMESTAMP - INTERVAL '30 days'`,
		`DELETE FROM inbox i
		 WHERE processed_at < CURRENT_TIMESTAMP - INTERVAL '60 days'
		   AND NOT EXISTS (SELECT 1 FROM outbox o WHERE o.id = i.event_id AND o.published_at IS NULL)`,
		`DELETE FROM dead_events
		 WHERE (source = 'identity' AND occurred_at < CURRENT_TIMESTAMP - INTERVAL '6 days')
		    OR (source <> 'identity' AND failed_at < CURRENT_TIMESTAMP - INTERVAL '30 days')`,
	}
	for _, statement := range statements {
		if _, err := conn.Exec(ctx, statement); err != nil {
			return fmt.Errorf("clean event tables error: %w", err)
		}
	}
	return nil
}

func wait(ctx context.Context, d time.Duration) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}
