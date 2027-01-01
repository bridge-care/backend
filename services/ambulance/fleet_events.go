package ambulance

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bridge-care/backend/internal/platform/events"
	"github.com/bridge-care/backend/internal/platform/ordersaga"
)

func RepublishOrders(ctx context.Context, pool *pgxpool.Pool) error {
	return ordersaga.Ambulance.Republish(ctx, pool)
}

func RepublishFleets(ctx context.Context, pool *pgxpool.Pool) error {
	return events.RepublishRows(ctx, pool, "ambulance_fleets", func(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
		f := struct {
			ID     uuid.UUID `json:"id"`
			Status string    `json:"operational_status"`
			Active bool      `json:"is_active"`
		}{ID: id}
		if err := tx.QueryRow(ctx, `SELECT operational_status::text,is_active FROM ambulance_fleets WHERE id=$1`, id).Scan(&f.Status, &f.Active); err != nil {
			return err
		}
		return events.Append(ctx, tx, "ambulance", "fleet_changed", id.String(), f)
	})
}
