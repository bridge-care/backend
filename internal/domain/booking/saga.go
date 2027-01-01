package booking

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"

	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/platform/events"
	"github.com/bridge-care/backend/internal/platform/ordersaga"
)

type ownedSlot struct {
	id, provider uuid.UUID
	start, end   time.Time
}

func loadOwnedSlot(ctx context.Context, tx pgx.Tx, id uuid.UUID) (ownedSlot, error) {
	slot := ownedSlot{id: id}
	err := tx.QueryRow(ctx, `SELECT healthcare_provider_id, lower(booking_period), upper(booking_period) FROM home_care_bookings WHERE id = $1`, id).
		Scan(&slot.provider, &slot.start, &slot.end)
	return slot, err
}

func PaymentSubscription(redisClient *redis.Client, logger audit.Logger) events.Subscription {
	return ordersaga.Booking.Subscription(func(ctx context.Context, tx pgx.Tx, o ordersaga.Order) error {
		slot, err := loadOwnedSlot(ctx, tx, o.Ref)
		if err != nil {
			return err
		}
		events.AfterCommit(ctx, func(ctx context.Context) {
			ReleaseSlotLocks(ctx, redisClient, slot.provider, slot.id, slot.start, slot.end)
			ordersaga.RecordChange(logger, o)
		})
		return nil
	})
}

func (r *Repository) ExpirePending(ctx context.Context, redisClient *redis.Client) error {
	var slots []ownedSlot
	err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		ids, err := ordersaga.Booking.ExpirePending(ctx, tx)
		if err != nil {
			return err
		}
		for _, id := range ids {
			slot, err := loadOwnedSlot(ctx, tx, id)
			if err != nil {
				return err
			}
			slots = append(slots, slot)
		}
		return nil
	})
	if err == nil {
		for _, slot := range slots {
			ReleaseSlotLocks(ctx, redisClient, slot.provider, slot.id, slot.start, slot.end)
		}
	}
	return err
}
