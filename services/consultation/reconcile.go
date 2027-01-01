package consultation

import (
	"context"
	"log/slog"
)

func (r *scheduler) RunReconciliation(ctx context.Context) {
	if r.pool == nil {
		return
	}
	repo := NewRepository(r.pool)
	if r.redis != nil {
		if err := repo.RestoreSessionTimers(ctx, r.redis); err != nil {
			slog.Error("consultation_restore_timers_failed", "error", err.Error())
		}
	}
	if err := repo.ExpirePending(ctx); err != nil {
		slog.Error("consultation_expire_pending_failed", "error", err.Error())
	}
	if err := repo.ReconcileWaitingRoom(ctx); err != nil {
		slog.Error("consultation_waiting_room_sla_failed", "error", err.Error())
	}
}
