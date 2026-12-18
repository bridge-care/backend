package worker

import (
	"context"
	"log/slog"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	goredis "github.com/redis/go-redis/v9"

	"github.com/bridge-care/backend/internal/domain/consultation"
	"github.com/bridge-care/backend/internal/platform/realtime"
)

const popDueMembersScript = `
local members = redis.call('ZRANGEBYSCORE', KEYS[1], '-inf', ARGV[1])
for _, member in ipairs(members) do
	redis.call('ZREM', KEYS[1], member)
end
return members
`

type Runner struct {
	pool              *pgxpool.Pool
	redis             *goredis.Client
	broker            realtime.Broker
	tickInterval      time.Duration
	reconcileInterval time.Duration
}

func NewRunner(pool *pgxpool.Pool, redisClient *goredis.Client, broker realtime.Broker) *Runner {
	if broker == nil && redisClient != nil {
		broker = realtime.NewBroker(redisClient)
	}
	return &Runner{
		pool:              pool,
		redis:             redisClient,
		broker:            broker,
		tickInterval:      1 * time.Second,
		reconcileInterval: 60 * time.Second,
	}
}

func (r *Runner) Run(ctx context.Context) {
	r.RunReconciliation(ctx)
	r.ProcessDueSchedules(ctx, time.Now().UTC())

	schedTicker := time.NewTicker(r.tickInterval)
	reconTicker := time.NewTicker(r.reconcileInterval)
	defer schedTicker.Stop()
	defer reconTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case now := <-schedTicker.C:
			r.ProcessDueSchedules(ctx, now.UTC())
		case <-reconTicker.C:
			r.RunReconciliation(ctx)
		}
	}
}

func (r *Runner) ProcessDueSchedules(ctx context.Context, now time.Time) {
	if r.redis == nil || r.pool == nil {
		return
	}
	cutoff := strconv.FormatInt(now.UTC().Unix(), 10)
	r.processDueWarnings(ctx, cutoff)
	r.processDueTerminations(ctx, cutoff)
}

func (r *Runner) processDueWarnings(ctx context.Context, cutoff string) {
	ids, err := popDueMembers(ctx, r.redis, consultation.WarningScheduleZSetKey, cutoff)
	if err != nil {
		slog.Error("worker_pop_warning_zset_failed", slog.String("error", err.Error()))
		return
	}
	for _, idStr := range ids {
		r.dispatchSingleWarning(ctx, idStr)
	}
}

func (r *Runner) dispatchSingleWarning(ctx context.Context, idStr string) {
	parsedID, err := uuid.Parse(idStr)
	if err != nil {
		return
	}
	guardKey := consultation.WarnedGuardKeyPrefix + idStr
	acquired, err := r.redis.SetNX(ctx, guardKey, "1", time.Hour).Result()
	if err != nil || !acquired {
		return
	}

	var active bool
	if err := r.pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM consultations WHERE id = $1 AND status = 'ACTIVE')", parsedID).Scan(&active); err != nil || !active {
		return
	}
	if r.broker == nil {
		return
	}
	channelName := "consultation:channel:" + idStr
	if err := r.broker.Publish(ctx, channelName, uuid.Nil, "SESSION_WARNING", map[string]any{
		"consultation_id":   idStr,
		"remaining_seconds": 60,
		"message":           "Sesi telekonsultasi akan berakhir dalam 60 detik.",
	}); err != nil {
		slog.Error("worker_publish_warning_failed", slog.String("consultation_id", idStr), slog.String("error", err.Error()))
	}
}

func (r *Runner) processDueTerminations(ctx context.Context, cutoff string) {
	ids, err := popDueMembers(ctx, r.redis, consultation.TerminationScheduleZSetKey, cutoff)
	if err != nil {
		slog.Error("worker_pop_termination_zset_failed", slog.String("error", err.Error()))
		return
	}
	for _, idStr := range ids {
		r.terminateConsultation(ctx, idStr)
	}
}

func (r *Runner) terminateConsultation(ctx context.Context, idStr string) {
	parsedID, err := uuid.Parse(idStr)
	if err != nil {
		return
	}
	tag, err := r.pool.Exec(ctx, `
		UPDATE consultations
		SET status = 'CONSULTATION_ENDED',
		    actual_ended_at = CURRENT_TIMESTAMP,
		    updated_at = CURRENT_TIMESTAMP
		WHERE id = $1 AND status = 'ACTIVE'
	`, parsedID)
	if err != nil {
		slog.Error("worker_terminate_consultation_failed", slog.String("consultation_id", idStr), slog.String("error", err.Error()))
		return
	}
	_ = r.redis.ZRem(ctx, consultation.WarningScheduleZSetKey, idStr).Err()
	if tag.RowsAffected() == 0 || r.broker == nil {
		return
	}
	channelName := "consultation:channel:" + idStr
	if err := r.broker.Publish(ctx, channelName, uuid.Nil, "SESSION_TERMINATED", map[string]any{
		"consultation_id": idStr,
		"reason":          "MAX_DURATION_REACHED",
		"message":         "Batas waktu telekonsultasi 30 menit telah berakhir.",
	}); err != nil {
		slog.Error("worker_publish_termination_failed", slog.String("consultation_id", idStr), slog.String("error", err.Error()))
	}
}

func popDueMembers(ctx context.Context, redisClient *goredis.Client, zsetKey, cutoff string) ([]string, error) {
	res, err := redisClient.Eval(ctx, popDueMembersScript, []string{zsetKey}, cutoff).Result()
	if err != nil {
		return nil, err
	}
	rawSlice, ok := res.([]any)
	if !ok {
		return nil, nil
	}
	out := make([]string, 0, len(rawSlice))
	for _, item := range rawSlice {
		if str, ok := item.(string); ok && str != "" {
			out = append(out, str)
		}
	}
	return out, nil
}
