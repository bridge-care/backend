package notification

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/bridge-care/backend/internal/platform/events"
	"github.com/bridge-care/backend/internal/platform/ordersaga"
)

func Subscriptions() []events.Subscription {
	subs := []events.Subscription{
		{Consumer: "notification_identity", Source: "identity", Names: []string{"user_changed"}, Handler: projectUser},
		{Consumer: "notification_payment", Source: "payment", Names: []string{ordersaga.Settled, ordersaga.Refunded}, Handler: projectPayment},
	}
	for source, kind := range map[string]string{"booking": ordersaga.BookingType, "consultation": ordersaga.ConsultationType, "ambulance": ordersaga.AmbulanceType} {
		subs = append(subs, events.Subscription{Consumer: "notification_" + source, Source: source, Names: []string{ordersaga.OrderChanged}, Handler: orderProjection(kind)})
	}
	return subs
}

func projectUser(ctx context.Context, tx pgx.Tx, e events.Event) error {
	var u struct {
		ID     uuid.UUID `json:"id"`
		Email  string    `json:"email"`
		Active bool      `json:"is_active"`
	}
	if err := e.Decode(&u); err != nil {
		return err
	}
	if u.ID == uuid.Nil || u.ID.String() != e.AggregateID {
		return events.ErrInvalidEvent
	}
	_, err := tx.Exec(ctx, `INSERT INTO notification_users (id,email,is_active,version) VALUES ($1,$2,$3,$4)
 ON CONFLICT (id) DO UPDATE SET email=EXCLUDED.email,is_active=EXCLUDED.is_active,version=EXCLUDED.version WHERE notification_users.version<EXCLUDED.version`, u.ID, u.Email, u.Active, e.Version)
	return err
}

func orderProjection(kind string) events.Handler {
	return func(ctx context.Context, tx pgx.Tx, e events.Event) error {
		var o ordersaga.Order
		if err := e.Decode(&o); err != nil {
			return err
		}
		if o.Type != kind || o.Ref == uuid.Nil || o.Ref.String() != e.AggregateID || o.PatientID == uuid.Nil {
			return events.ErrInvalidEvent
		}
		if o.Code != "" {
			_, err := tx.Exec(ctx, `INSERT INTO notification_orders (order_type,order_ref,patient_id,order_code,version) VALUES ($1,$2,$3,$4,$5)
    ON CONFLICT (order_type,order_ref) DO UPDATE SET patient_id=EXCLUDED.patient_id,order_code=EXCLUDED.order_code,version=EXCLUDED.version WHERE notification_orders.version<EXCLUDED.version`, kind, o.Ref, o.PatientID, o.Code, e.Version)
			if err != nil {
				return err
			}
		}
		if o.SnapshotOnly || orderMessages[kind][o.Status] == "" {
			return nil
		}
		return enqueue(ctx, tx, e, kind, o.Ref, o.Status)
	}
}

func projectPayment(ctx context.Context, tx pgx.Tx, e events.Event) error {
	var target struct {
		ordersaga.Target
		SettledAt   time.Time `json:"settled_at"`
		RefundedAt  time.Time `json:"refunded_at"`
		Reannounced bool      `json:"reannounced"`
	}
	if err := e.Decode(&target); err != nil {
		return err
	}
	if orderMessages[target.Type] == nil || target.Ref == uuid.Nil || target.OrderID == "" || target.OrderID != e.AggregateID {
		return events.ErrInvalidEvent
	}
	if e.Name == ordersaga.Settled && target.Reannounced {
		return nil
	}
	at := target.SettledAt
	if e.Name == ordersaga.Refunded {
		at = target.RefundedAt
	}
	if !at.IsZero() && at.Before(e.OccurredAt) {
		e.OccurredAt = at
	}
	return enqueue(ctx, tx, e, target.Type, target.Ref, e.Name)
}

func enqueue(ctx context.Context, tx pgx.Tx, e events.Event, kind string, ref uuid.UUID, name string) error {
	_, err := tx.Exec(ctx, `INSERT INTO notification_deliveries (order_type,order_ref,event_name,channel,status)
 SELECT $1,$2,$3,channel,CASE WHEN $4::timestamptz < CURRENT_TIMESTAMP - interval '24 hours' THEN 'SKIPPED' ELSE 'PENDING' END
 FROM (VALUES ('EMAIL'),('FCM')) c(channel) ON CONFLICT (order_type,order_ref,event_name,channel) DO NOTHING`, kind, ref, name, e.OccurredAt)
	return err
}

var orderMessages = map[string]map[string]string{
	ordersaga.BookingType:      {"CONFIRMED": "Pesanan dikonfirmasi", "IN_TRANSIT": "Tenaga kesehatan sedang menuju lokasi", "IN_SERVICE": "Layanan dimulai", "COMPLETED": "Layanan selesai"},
	ordersaga.ConsultationType: {"PAID_WAITING_DOCTOR": "Menunggu dokter", "ACTIVE": "Konsultasi dimulai", "SUMMARY_FILED": "Ringkasan konsultasi tersedia"},
	ordersaga.AmbulanceType:    {"FLEET_ASSIGNED": "Armada ditugaskan", "EN_ROUTE_PICKUP": "Ambulans menuju penjemputan", "ON_SCENE": "Ambulans tiba di penjemputan", "ARRIVED_HOSPITAL": "Ambulans tiba di rumah sakit"},
}
