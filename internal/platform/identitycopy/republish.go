package identitycopy

import (
	"context"
	"fmt"
	"github.com/bridge-care/backend/internal/platform/events"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type replayTarget struct {
	name, table string
	appendEvent func(context.Context, pgx.Tx, uuid.UUID) error
}

func Republish(ctx context.Context, pool *pgxpool.Pool, only string) error {
	targets, err := replayTargets(only)
	if err != nil {
		return err
	}
	for _, target := range targets {
		if err := events.RepublishRows(ctx, pool, target.table, target.appendEvent); err != nil {
			return fmt.Errorf("republish identity %s: %w", target.name, err)
		}
	}
	return nil
}

func replayTargets(only string) ([]replayTarget, error) {
	all := []replayTarget{{"users", users, AppendUser}, {"providers", providers, AppendProvider}, {"files", files, AppendFile}}
	if only == "" {
		return all, nil
	}
	selected := make(map[string]bool)
	for _, name := range strings.Split(only, ",") {
		name = strings.TrimSpace(name)
		switch name {
		case "users", "providers", "files":
			selected[name] = true
		default:
			return nil, fmt.Errorf("invalid republish target %q; choose users, providers, or files", name)
		}
	}
	var targets []replayTarget
	for _, target := range all {
		if selected[target.name] {
			targets = append(targets, target)
		}
	}
	return targets, nil
}
