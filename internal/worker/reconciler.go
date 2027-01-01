package worker

import (
	"context"
	"log/slog"

	"github.com/bridge-care/backend/internal/domain/booking"
	"github.com/bridge-care/backend/internal/domain/consultation"
	"github.com/bridge-care/backend/internal/domain/payment"
)

func (r *Runner) RunReconciliation(ctx context.Context) {
	if r.pool == nil {
		return
	}
	r.SyncActiveConsultationsToZSet(ctx)
	r.ReconcileExpiredPayments(ctx)
	r.ReconcileWaitingRoomSLA(ctx)
}

func (r *Runner) SyncActiveConsultationsToZSet(ctx context.Context) {
	if r.redis == nil || r.pool == nil {
		return
	}
	if err := consultation.NewRepository(r.pool).RestoreSessionTimers(ctx, r.redis); err != nil {
		slog.Error("worker_sync_active_consultations_failed", "error", err.Error())
	}
}

func (r *Runner) ReconcileExpiredPayments(ctx context.Context) {
	pay := payment.NewRepository(r.pool)
	for _, job := range []struct {
		name string
		run  func(context.Context) error
	}{
		{"expire_payments", pay.ExpirePending},
		{"expire_bookings", func(ctx context.Context) error { return booking.NewRepository(r.pool).ExpirePending(ctx, r.redis) }},
		{"expire_consultations", consultation.NewRepository(r.pool).ExpirePending},
		{"reannounce_settlements", pay.ReannounceSettlements},
	} {
		if err := job.run(ctx); err != nil {
			slog.Error("worker_reconciliation_failed", "job", job.name, "error", err.Error())
		}
	}
}

func (r *Runner) ReconcileWaitingRoomSLA(ctx context.Context) {
	if err := consultation.NewRepository(r.pool).ReconcileWaitingRoom(ctx); err != nil {
		slog.Error("worker_reconcile_waiting_room_sla_failed", "error", err.Error())
	}
}
