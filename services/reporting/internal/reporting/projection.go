package reporting

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/platform/events"
	"github.com/bridge-care/backend/internal/platform/ordersaga"
)

func Subscriptions() []events.Subscription {
	subs := []events.Subscription{
		{Consumer: "reporting_providers", Source: "identity", Names: []string{"provider_changed"}, Handler: projectProvider},
		{Consumer: "reporting_fleets", Source: "ambulance", Names: []string{"fleet_changed"}, Handler: projectFleet},
		{Consumer: "reporting_ledger", Source: "payment", Names: []string{"ledger_posted"}, Handler: projectLedger},
	}
	for source, kind := range map[string]string{"booking": ordersaga.BookingType, "consultation": ordersaga.ConsultationType, "ambulance": ordersaga.AmbulanceType} {
		subs = append(subs, events.Subscription{Consumer: "reporting_orders_" + source, Source: source, Names: []string{ordersaga.OrderChanged}, Handler: orderProjection(kind)})
	}
	for _, source := range audit.Sources() {
		subs = append(subs, events.Subscription{Consumer: "reporting_audit_" + source, Source: source, Names: []string{audit.Recorded}, Handler: projectAudit})
	}
	return subs
}

func orderProjection(kind string) events.Handler {
	return func(ctx context.Context, tx pgx.Tx, e events.Event) error {
		var o ordersaga.Order
		if err := e.Decode(&o); err != nil {
			return err
		}
		if o.Type != kind || o.Ref == uuid.Nil || o.Ref.String() != e.AggregateID || o.Status == "" {
			return events.ErrInvalidEvent
		}
		_, err := tx.Exec(ctx, `INSERT INTO reporting_orders (order_type,order_ref,status,version) VALUES ($1,$2,$3,$4)
    ON CONFLICT (order_type,order_ref) DO UPDATE SET status=EXCLUDED.status,version=EXCLUDED.version WHERE reporting_orders.version<EXCLUDED.version`, kind, o.Ref, o.Status, e.Version)
		return err
	}
}

func projectProvider(ctx context.Context, tx pgx.Tx, e events.Event) error {
	var p struct {
		ID     uuid.UUID `json:"id"`
		Status string    `json:"verification_status"`
	}
	if err := e.Decode(&p); err != nil {
		return err
	}
	if p.ID == uuid.Nil || p.ID.String() != e.AggregateID {
		return events.ErrInvalidEvent
	}
	if p.Status == "" {
		return nil
	}
	_, err := tx.Exec(ctx, `INSERT INTO reporting_providers (id,verification_status,version) VALUES ($1,$2,$3)
 ON CONFLICT (id) DO UPDATE SET verification_status=EXCLUDED.verification_status,version=EXCLUDED.version WHERE reporting_providers.version<EXCLUDED.version`, p.ID, p.Status, e.Version)
	return err
}

func projectFleet(ctx context.Context, tx pgx.Tx, e events.Event) error {
	var f struct {
		ID     uuid.UUID `json:"id"`
		Status string    `json:"operational_status"`
		Active *bool     `json:"is_active"`
	}
	if err := e.Decode(&f); err != nil {
		return err
	}
	if f.ID == uuid.Nil || f.ID.String() != e.AggregateID || f.Status == "" || f.Active == nil {
		return events.ErrInvalidEvent
	}
	_, err := tx.Exec(ctx, `INSERT INTO reporting_fleets (id,operational_status,is_active,version) VALUES ($1,$2,$3,$4)
 ON CONFLICT (id) DO UPDATE SET operational_status=EXCLUDED.operational_status,is_active=EXCLUDED.is_active,version=EXCLUDED.version WHERE reporting_fleets.version<EXCLUDED.version`, f.ID, f.Status, *f.Active, e.Version)
	return err
}

func projectLedger(ctx context.Context, tx pgx.Tx, e events.Event) error {
	var data struct {
		Balance *decimal.Decimal `json:"balance_after"`
	}
	if err := e.Decode(&data); err != nil {
		return err
	}
	if e.AggregateID != "ledger" || data.Balance == nil {
		return events.ErrInvalidEvent
	}
	_, err := tx.Exec(ctx, `INSERT INTO reporting_ledger (singleton,balance_after,version) VALUES (TRUE,$1,$2)
 ON CONFLICT (singleton) DO UPDATE SET balance_after=EXCLUDED.balance_after,version=EXCLUDED.version WHERE reporting_ledger.version<EXCLUDED.version`, *data.Balance, e.Version)
	return err
}
