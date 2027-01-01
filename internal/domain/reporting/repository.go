package reporting

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

type Repository struct{ pool *pgxpool.Pool }

func NewRepository(pool *pgxpool.Pool) *Repository { return &Repository{pool: pool} }

func (r *Repository) GetOperationalMetrics(ctx context.Context) (*OperationalMetrics, error) {
	var m OperationalMetrics
	err := r.pool.QueryRow(ctx, `SELECT
   (SELECT count(*) FROM reporting_orders WHERE order_type = 'BOOKING' AND status IN ('CONFIRMED','IN_TRANSIT','IN_SERVICE')),
   (SELECT count(*) FROM reporting_orders WHERE order_type = 'CONSULTATION' AND status IN ('PAID_WAITING_DOCTOR','ACTIVE')),
   (SELECT count(*) FROM reporting_orders WHERE order_type = 'AMBULANCE' AND status IN ('SEARCHING_FLEET','FLEET_ASSIGNED','EN_ROUTE_PICKUP','ON_SCENE','EN_ROUTE_HOSPITAL')),
   (SELECT count(*) FROM reporting_providers WHERE verification_status = 'PENDING'),
   (SELECT count(*) FROM reporting_orders WHERE order_type IN ('BOOKING','CONSULTATION','AMBULANCE') AND status = 'REQUIRES_REFUND'),
   (SELECT count(*) FROM reporting_fleets WHERE is_active AND operational_status = 'AVAILABLE'),
   (SELECT count(*) FROM reporting_fleets WHERE is_active AND operational_status IN ('ASSIGNED','DISPATCHED')),
   COALESCE((SELECT balance_after FROM reporting_ledger WHERE singleton), 0)`).Scan(&m.ActiveBookings, &m.ActiveConsultations, &m.ActiveAmbulanceRequests, &m.PendingProviderVerification, &m.RequiresRefundCount, &m.AvailableFleets, &m.DispatchedFleets, &m.LedgerBalance)
	return &m, err
}
