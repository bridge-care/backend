package events

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

const (
	MaxAttempts      = 10
	handlerTimeout   = 20 * time.Second
	afterCommitLimit = 10 * time.Second
	rollbackTimeout  = 5 * time.Second
	deadEventTimeout = 5 * time.Second
	maxRetryBackoff  = time.Minute
)

type Handler func(ctx context.Context, tx pgx.Tx, event Event) error

type Subscription struct {
	Consumer string
	Source   string
	Names    []string
	Handler  Handler
}

func (s Subscription) accepts(event Event) bool {
	return s.Source == event.Source && slices.Contains(s.Names, event.Name)
}

type afterCommitKey struct{}

func AfterCommit(ctx context.Context, fn func(context.Context)) {
	if hooks, ok := ctx.Value(afterCommitKey{}).(*[]func(context.Context)); ok {
		*hooks = append(*hooks, fn)
	}
}

type Processor struct {
	pool *pgxpool.Pool
}

func NewProcessor(pool *pgxpool.Pool) *Processor {
	return &Processor{pool: pool}
}

func (p *Processor) Process(ctx context.Context, sub Subscription, event Event, attempt int) error {
	ctx = otel.GetTextMapPropagator().Extract(ctx, propagation.MapCarrier(event.TraceContext))
	ctx, span := otel.Tracer("events").Start(
		ctx, "process "+event.Subject(),
		trace.WithSpanKind(trace.SpanKindConsumer),
		trace.WithAttributes(
			attribute.String("messaging.consumer.name", sub.Consumer),
			attribute.String("messaging.message.id", event.ID.String()),
			attribute.Int("messaging.delivery.attempt", attempt),
		),
	)
	defer span.End()

	err := p.handle(ctx, sub, event)
	if err == nil {
		return nil
	}
	span.RecordError(err)
	span.SetStatus(codes.Error, "event handler failed")
	attrs := []any{
		slog.String("consumer", sub.Consumer),
		slog.String("subject", event.Subject()),
		slog.String("event_id", event.ID.String()),
		slog.Int("attempt", attempt),
		slog.String("error", err.Error()),
	}
	if attempt < MaxAttempts || ctx.Err() != nil {
		slog.Warn("event_handler_failed", attrs...)
		return err
	}
	if deadErr := p.recordDead(ctx, sub, event, attempt, err); deadErr != nil {
		return deadErr
	}
	slog.Error("event_moved_to_dead_events", attrs...)
	return nil
}

func (p *Processor) handle(ctx context.Context, sub Subscription, event Event) (err error) {
	hooks := make([]func(context.Context), 0)
	txCtx, cancel := context.WithTimeout(context.WithValue(ctx, afterCommitKey{}, &hooks), handlerTimeout)
	defer cancel()

	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("event handler panic: %v", recovered)
		}
	}()

	tx, err := p.pool.Begin(txCtx)
	if err != nil {
		return fmt.Errorf("begin event tx error: %w", err)
	}
	defer func() {
		rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackTimeout)
		defer cancel()
		_ = tx.Rollback(rollbackCtx)
	}()

	tag, err := tx.Exec(txCtx, `
		INSERT INTO inbox (consumer, event_id)
		VALUES ($1, $2)
		ON CONFLICT DO NOTHING
	`, sub.Consumer, event.ID)
	if err != nil {
		return fmt.Errorf("record inbox error: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil
	}
	if err := sub.Handler(txCtx, tx, event); err != nil {
		return err
	}
	if err := tx.Commit(txCtx); err != nil {
		return fmt.Errorf("commit event tx error: %w", err)
	}
	hookCtx, cancelHooks := context.WithTimeout(ctx, afterCommitLimit)
	defer cancelHooks()
	for _, hook := range hooks {
		runHook(hookCtx, hook)
	}
	return nil
}

func runHook(ctx context.Context, hook func(context.Context)) {
	defer func() {
		if recovered := recover(); recovered != nil {
			slog.Error("event_after_commit_panic", slog.Any("panic", recovered))
		}
	}()
	hook(ctx)
}

func (p *Processor) recordDead(ctx context.Context, sub Subscription, event Event, attempt int, cause error) error {
	ctx, cancel := context.WithTimeout(ctx, deadEventTimeout)
	defer cancel()
	envelope, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("marshal dead event error: %w", err)
	}
	if _, err := p.pool.Exec(ctx, `
		WITH terminal AS (
			INSERT INTO inbox (consumer, event_id)
			VALUES ($1, $2)
			ON CONFLICT DO NOTHING
			RETURNING consumer, event_id
		)
		INSERT INTO dead_events (consumer, event_id, source, name, envelope, attempts, last_error, occurred_at)
		SELECT consumer, event_id, $3, $4, $5, $6, $7, $8 FROM terminal
		ON CONFLICT DO NOTHING
	`, sub.Consumer, event.ID, event.Source, event.Name, envelope, attempt, cause.Error(), event.OccurredAt); err != nil {
		return fmt.Errorf("record dead event error: %w", err)
	}
	return nil
}

func retryBackoff(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	if attempt > 7 {
		return maxRetryBackoff
	}
	return min(time.Duration(1<<(attempt-1))*time.Second, maxRetryBackoff)
}
