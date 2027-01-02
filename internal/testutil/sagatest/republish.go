package sagatest

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bridge-care/backend/internal/platform/identitycopy"
	"github.com/bridge-care/backend/services/ambulance"
	"github.com/bridge-care/backend/services/booking"
	"github.com/bridge-care/backend/services/consultation"
	"github.com/bridge-care/backend/services/payment"
)

func RepublishSources(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	if err := identitycopy.Republish(t.Context(), pool, ""); err != nil {
		t.Fatalf("republish identity: %v", err)
	}
	for _, source := range []struct {
		name string
		run  func(context.Context, *pgxpool.Pool) error
	}{
		{"booking orders", booking.RepublishOrders},
		{"ambulance orders", ambulance.RepublishOrders},
		{"consultation orders", consultation.RepublishOrders},
		{"ambulance fleets", ambulance.RepublishFleets},
		{"payment ledger", payment.RepublishLedger},
		{"consultation attachments", consultation.RepublishAttachments},
	} {
		if err := source.run(t.Context(), pool); err != nil {
			t.Fatalf("republish %s: %v", source.name, err)
		}
	}
}
