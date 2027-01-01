package identitycopy

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/bridge-care/backend/internal/platform/events"
)

const (
	bookingUsers          = "booking_users"
	bookingProviders      = "booking_providers"
	consultationUsers     = "consultation_users"
	consultationProviders = "consultation_providers"
	consultationFiles     = "consultation_files"
	ambulanceUsers        = "ambulance_users"
)

type projection struct {
	table, columns, event string
}

type consumer struct {
	name        string
	projections []projection
}

func consumers() []consumer {
	return []consumer{
		{"booking_identity", []projection{
			{bookingUsers, userColumns, userChanged},
			{bookingProviders, providerColumns, providerChanged},
		}},
		{"consultation_identity", []projection{
			{consultationUsers, userColumns, userChanged},
			{consultationProviders, consultationProviderColumns, providerChanged},
			{consultationFiles, fileColumns, fileUploaded},
		}},
		{"ambulance_identity", []projection{
			{ambulanceUsers, userColumns, userChanged},
		}},
	}
}

func Subscriptions(only ...string) []events.Subscription {
	var subscriptions []events.Subscription
	for _, c := range consumers() {
		if len(only) > 0 && !slices.Contains(only, c.name) {
			continue
		}
		names := make([]string, 0, len(c.projections))
		for _, p := range c.projections {
			names = append(names, p.event)
		}
		subscriptions = append(subscriptions, events.Subscription{
			Consumer: c.name, Source: source, Names: names, Handler: c.apply,
		})
	}
	return subscriptions
}

func (c consumer) apply(ctx context.Context, tx pgx.Tx, event events.Event) error {
	for _, p := range c.projections {
		if p.event == event.Name {
			return p.apply(ctx, tx, event)
		}
	}
	return events.ErrInvalidEvent
}

func (p projection) apply(ctx context.Context, tx pgx.Tx, event events.Event) error {
	id, args, err := p.decode(event)
	if err != nil {
		return err
	}
	if id == uuid.Nil || id.String() != event.AggregateID || event.Version <= 0 {
		return events.ErrInvalidEvent
	}
	if _, err := tx.Exec(ctx, p.statement(), append(args, event.Version)...); err != nil {
		return fmt.Errorf("project identity event into %s: %w", p.table, err)
	}
	return nil
}

func (p projection) decode(event events.Event) (uuid.UUID, []any, error) {
	switch event.Name {
	case userChanged:
		var s userSnapshot
		err := event.Decode(&s)
		return s.ID, []any{s.ID, s.Role, s.Active, s.FullName, s.Email, s.Phone}, err
	case providerChanged:
		var s providerSnapshot
		err := event.Decode(&s)
		args := []any{s.ID, s.UserID, s.Verified, s.Rate}
		if p.table == bookingProviders {
			args = []any{s.ID, s.UserID, s.Verified, s.Specialization, s.STR, s.Rate, s.Bio, s.Rating, s.Reviews}
		}
		return s.ID, args, err
	case fileUploaded:
		var s fileSnapshot
		err := event.Decode(&s)
		return s.ID, []any{s.ID, s.UploaderID}, err
	default:
		return uuid.Nil, nil, events.ErrInvalidEvent
	}
}

func (p projection) statement() string {
	columns := strings.Split(p.columns+", version", ", ")
	params := make([]string, len(columns))
	assignments := make([]string, 0, len(columns)-1)
	for i, col := range columns {
		params[i] = "$" + strconv.Itoa(i+1)
		if i != 0 {
			assignments = append(assignments, col+" = EXCLUDED."+col)
		}
	}
	return "INSERT INTO " + p.table + " (" + strings.Join(columns, ", ") + ") VALUES (" + strings.Join(params, ", ") + ")" +
		" ON CONFLICT (id) DO UPDATE SET " + strings.Join(assignments, ", ") + " WHERE " + p.table + ".version < EXCLUDED.version"
}
