package reporting

import (
	"github.com/shopspring/decimal"
)

type OperationalMetrics struct {
	ActiveBookings              int64           `json:"active_bookings"`
	ActiveConsultations         int64           `json:"active_consultations"`
	ActiveAmbulanceRequests     int64           `json:"active_ambulance_requests"`
	PendingProviderVerification int64           `json:"pending_provider_verifications"`
	RequiresRefundCount         int64           `json:"requires_refund_count"`
	AvailableFleets             int64           `json:"available_fleets"`
	DispatchedFleets            int64           `json:"dispatched_fleets"`
	LedgerBalance               decimal.Decimal `json:"ledger_balance"`
}
type AuditLogFilter struct {
	Action     string
	EntityType string
	Cursor     string
	Limit      int
}
