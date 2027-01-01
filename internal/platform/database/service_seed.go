package database

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type SeedSnapshot func(context.Context, pgx.Tx, uuid.UUID) error

func SeedService(ctx context.Context, pool *pgxpool.Pool, service string, userSnapshot, providerSnapshot SeedSnapshot) error {
	ids, now := defaultSeedIDs(), time.Now().UTC()
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		switch service {
		case "identity":
			if err := seedUsersAndProfile(ctx, tx, ids, now, userSnapshot); err != nil {
				return err
			}
			return seedProviders(ctx, tx, ids, now, providerSnapshot)
		case "booking":
			return seedServicesAndLinks(ctx, tx, ids, now)
		case "consultation":
			return seedDoctorSchedules(ctx, tx, ids, now)
		case "ambulance":
			return seedAmbulanceResources(ctx, tx, ids, now)
		default:
			return fmt.Errorf("no seed data for service %q", service)
		}
	})
}
