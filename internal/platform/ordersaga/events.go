package ordersaga

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/platform/events"
)

const (
	BookingType      = "BOOKING"
	ConsultationType = "CONSULTATION"
	AmbulanceType    = "AMBULANCE"
	PaymentSource    = "payment"
	OrderChanged     = "order_changed"
	Settled          = "settled"
	Closed           = "closed"
	Refunded         = "refunded"
)

type Order struct {
	Code         string          `json:"order_code"`
	SnapshotOnly bool            `json:"snapshot_only,omitempty"`
	Ref          uuid.UUID       `json:"order_ref"`
	Type         string          `json:"order_type"`
	PatientID    uuid.UUID       `json:"patient_id"`
	Status       string          `json:"status"`
	Amount       decimal.Decimal `json:"amount"`
	RefundReason *string         `json:"refund_reason"`
	PaidAt       *time.Time      `json:"paid_at"`
}

type Target struct {
	OrderID string    `json:"order_id"`
	Type    string    `json:"order_type"`
	Ref     uuid.UUID `json:"order_ref"`
}

type Settlement struct {
	Target
	Amount      decimal.Decimal `json:"gross_amount"`
	At          time.Time       `json:"settled_at"`
	Reannounced bool            `json:"reannounced,omitempty"`
}

type Closure struct {
	Target
	Reason string `json:"reason"`
}

type Refund struct {
	Target
	Amount decimal.Decimal `json:"gross_amount"`
	At     time.Time       `json:"refunded_at"`
}

func AppendPayment(ctx context.Context, tx pgx.Tx, orderID, name string, payload any) error {
	return events.Append(ctx, tx, PaymentSource, name, orderID, payload)
}

type Store struct {
	source, kind, table, amount, code, enum, pending, confirmed string
}

var (
	Booking      = Store{"booking", BookingType, "home_care_bookings", "total_price", "booking_code", "booking_status_enum", "PENDING_PAYMENT", "CONFIRMED"}
	Consultation = Store{"consultation", ConsultationType, "consultations", "price", "consultation_code", "consultation_status_enum", "PENDING_PAYMENT", "PAID_WAITING_DOCTOR"}
	Ambulance    = Store{"ambulance", AmbulanceType, "ambulance_requests", "total_fare", "request_code", "ambulance_request_status_enum", "ARRIVED_HOSPITAL", "COMPLETED"}
)

func (s Store) Read(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Order, error) {
	o := Order{Ref: id, Type: s.kind}
	query := "SELECT patient_id, status::text, COALESCE(" + s.amount + ", 0), refund_reason, paid_at, " + s.code + " FROM " + s.table + " WHERE id = $1 FOR NO KEY UPDATE"
	err := tx.QueryRow(ctx, query, id).Scan(&o.PatientID, &o.Status, &o.Amount, &o.RefundReason, &o.PaidAt, &o.Code)
	if err != nil {
		return o, fmt.Errorf("read %s order snapshot: %w", s.source, err)
	}
	return o, nil
}

func (s Store) Append(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	return s.appendOrder(ctx, tx, id, false)
}

func (s Store) appendOrder(ctx context.Context, tx pgx.Tx, id uuid.UUID, snapshotOnly bool) error {
	o, err := s.Read(ctx, tx, id)
	if err != nil {
		return err
	}
	o.SnapshotOnly = snapshotOnly
	return events.Append(ctx, tx, s.source, OrderChanged, id.String(), o)
}

func (s Store) Exec(ctx context.Context, tx pgx.Tx, id uuid.UUID, query string, args ...any) (bool, error) {
	tag, err := tx.Exec(ctx, query, args...)
	if err != nil || tag.RowsAffected() == 0 {
		return false, err
	}
	return true, s.Append(ctx, tx, id)
}

func (s Store) Republish(ctx context.Context, pool *pgxpool.Pool) error {
	return events.RepublishRows(ctx, pool, s.table, func(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
		return s.appendOrder(ctx, tx, id, true)
	})
}
