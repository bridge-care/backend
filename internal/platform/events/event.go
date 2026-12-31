package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
)

var ErrInvalidEvent = errors.New("invalid event")

var namePattern = regexp.MustCompile(`^[a-z][a-z_]*$`)

type Event struct {
	ID           uuid.UUID         `json:"id"`
	Source       string            `json:"source"`
	Name         string            `json:"name"`
	AggregateID  string            `json:"aggregate_id"`
	Version      int64             `json:"version"`
	OccurredAt   time.Time         `json:"occurred_at"`
	TraceContext map[string]string `json:"trace_context,omitempty"`
	Data         json.RawMessage   `json:"data"`
}

func (e Event) Subject() string {
	return subject(e.Source, e.Name)
}

func (e Event) Decode(target any) error {
	if err := json.Unmarshal(e.Data, target); err != nil {
		return fmt.Errorf("decode event %s error: %w", e.Subject(), err)
	}
	return nil
}

func Append(ctx context.Context, tx pgx.Tx, source, name, aggregateID string, data any) error {
	if !namePattern.MatchString(source) || !namePattern.MatchString(name) || aggregateID == "" {
		return fmt.Errorf("%w: source=%q name=%q aggregate=%q", ErrInvalidEvent, source, name, aggregateID)
	}
	payload, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("marshal event %s error: %w", subject(source, name), err)
	}
	carrier := propagation.MapCarrier{}
	otel.GetTextMapPropagator().Inject(ctx, carrier)
	traceContext, err := json.Marshal(carrier)
	if err != nil {
		return fmt.Errorf("marshal trace context error: %w", err)
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, source+":"+aggregateID); err != nil {
		return fmt.Errorf("lock event aggregate %s error: %w", subject(source, name), err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO outbox (id, source, name, aggregate_id, payload, trace_context)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, uuid.New(), source, name, aggregateID, payload, traceContext); err != nil {
		return fmt.Errorf("append event %s error: %w", subject(source, name), err)
	}
	return nil
}

func subject(source, name string) string {
	return "bridgecare." + source + "." + name + ".v1"
}
