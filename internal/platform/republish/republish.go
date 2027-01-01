package republish

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bridge-care/backend/internal/domain/ambulance"
	"github.com/bridge-care/backend/internal/domain/payment"
	"github.com/bridge-care/backend/internal/platform/identitycopy"
	"github.com/bridge-care/backend/internal/platform/ordersaga"
)

func Run(ctx context.Context, pool *pgxpool.Pool, only string) error {
	all := []string{"users", "providers", "files", "orders", "fleets", "ledger"}
	selected := map[string]bool{}
	for _, name := range strings.Split(only, ",") {
		name = strings.TrimSpace(name)
		if only != "" {
			selected[name] = true
		}
	}
	for name := range selected {
		switch name {
		case "users", "providers", "files", "orders", "fleets", "ledger":
		default:
			return fmt.Errorf("invalid republish target %q", name)
		}
	}
	for _, name := range all {
		if only != "" && !selected[name] {
			continue
		}
		if err := runTarget(ctx, pool, name); err != nil {
			return fmt.Errorf("republish %s: %w", name, err)
		}
	}
	return nil
}

func runTarget(ctx context.Context, pool *pgxpool.Pool, name string) error {
	switch name {
	case "orders":
		for _, store := range []ordersaga.Store{ordersaga.Booking, ordersaga.Consultation, ordersaga.Ambulance} {
			if err := store.Republish(ctx, pool); err != nil {
				return err
			}
		}
		return nil
	case "fleets":
		return ambulance.RepublishFleets(ctx, pool)
	case "ledger":
		return payment.RepublishLedger(ctx, pool)
	default:
		return identitycopy.Republish(ctx, pool, name)
	}
}
