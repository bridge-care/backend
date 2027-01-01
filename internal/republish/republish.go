package republish

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bridge-care/backend/internal/platform/identitycopy"
	"github.com/bridge-care/backend/services/ambulance"
	"github.com/bridge-care/backend/services/booking"
	"github.com/bridge-care/backend/services/consultation"
	"github.com/bridge-care/backend/services/payment"
)

func Run(ctx context.Context, pool *pgxpool.Pool, only string) error {
	all := []string{"users", "providers", "files", "orders", "fleets", "ledger", "attachments"}
	selected := map[string]bool{}
	for _, name := range strings.Split(only, ",") {
		name = strings.TrimSpace(name)
		if only != "" {
			selected[name] = true
		}
	}
	for name := range selected {
		switch name {
		case "users", "providers", "files", "orders", "fleets", "ledger", "attachments":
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
		if err := booking.RepublishOrders(ctx, pool); err != nil {
			return err
		}
		if err := ambulance.RepublishOrders(ctx, pool); err != nil {
			return err
		}
		return consultation.RepublishOrders(ctx, pool)
	case "attachments":
		return consultation.RepublishAttachments(ctx, pool)
	case "fleets":
		return ambulance.RepublishFleets(ctx, pool)
	case "ledger":
		return payment.RepublishLedger(ctx, pool)
	default:
		return identitycopy.Republish(ctx, pool, name)
	}
}
