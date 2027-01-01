package booking

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const slotLockTTLSeconds = 900

var jakartaZone = time.FixedZone("Asia/Jakarta", 7*3600)

var acquireSlotBucketsScript = redis.NewScript(`
for i = 1, #KEYS do
	if redis.call("EXISTS", KEYS[i]) == 1 then
		return 0
	end
end
for i = 1, #KEYS do
	redis.call("SET", KEYS[i], ARGV[1], "EX", tonumber(ARGV[2]))
end
return 1
`)

var deleteOwnedSlotLocksScript = redis.NewScript(`
local deleted = 0
for i = 1, #KEYS do
	if redis.call("GET", KEYS[i]) == ARGV[1] then
		deleted = deleted + redis.call("DEL", KEYS[i])
	end
end
return deleted
`)

func ValidateSlotWindow(start time.Time, end time.Time) (int64, error) {
	if start.IsZero() || end.IsZero() || !end.After(start) {
		return 0, ErrInvalidTimeRange
	}
	if start.UTC().Before(time.Now().UTC()) {
		return 0, ErrInvalidTimeRange
	}

	sLocal := start.In(jakartaZone)
	eLocal := end.In(jakartaZone)
	if !isExactHour(sLocal) || !isExactHour(eLocal) {
		return 0, ErrInvalidTimeRange
	}

	dur := eLocal.Sub(sLocal)
	if dur != time.Hour && dur != 2*time.Hour {
		return 0, ErrInvalidTimeRange
	}

	sameDay := sLocal.Year() == eLocal.Year() && sLocal.YearDay() == eLocal.YearDay()
	if !sameDay || sLocal.Hour() < 8 || eLocal.Hour() > 18 {
		return 0, ErrInvalidTimeRange
	}

	return int64(dur / time.Hour), nil
}

func isExactHour(t time.Time) bool {
	return t.Minute() == 0 && t.Second() == 0 && t.Nanosecond() == 0
}

func SlotLockKeys(providerID uuid.UUID, start time.Time, end time.Time) []string {
	var keys []string
	for cur := start.UTC(); cur.Before(end.UTC()); cur = cur.Add(time.Hour) {
		keys = append(keys, fmt.Sprintf("lock:slot:%s:%d", providerID, cur.Unix()))
	}
	return keys
}

func AcquireSlotLocks(ctx context.Context, rdb *redis.Client, providerID uuid.UUID, bookingID uuid.UUID, start time.Time, end time.Time) error {
	if rdb == nil {
		return nil
	}
	keys := SlotLockKeys(providerID, start, end)
	if len(keys) == 0 {
		return ErrInvalidTimeRange
	}
	res, err := acquireSlotBucketsScript.Run(ctx, rdb, keys, bookingID.String(), slotLockTTLSeconds).Int()
	if err != nil {
		return fmt.Errorf("redis lua slot lock error: %w", err)
	}
	if res == 0 {
		return ErrSlotAlreadyLocked
	}
	return nil
}

func ReleaseSlotLocks(ctx context.Context, rdb *redis.Client, providerID uuid.UUID, bookingID uuid.UUID, start time.Time, end time.Time) {
	if rdb == nil {
		return
	}
	keys := SlotLockKeys(providerID, start, end)
	if len(keys) > 0 {
		_ = deleteOwnedSlotLocksScript.Run(ctx, rdb, keys, bookingID.String()).Err()
	}
}

func BuildDailySlotWindows(dateStr string) (time.Time, time.Time, []SlotWindow, error) {
	if dateStr == "" {
		now := time.Now().In(jakartaZone)
		dateStr = now.Format("2006-01-02")
	}
	parsed, err := time.ParseInLocation("2006-01-02", dateStr, jakartaZone)
	if err != nil {
		return time.Time{}, time.Time{}, nil, ErrInvalidDate
	}

	slots := make([]SlotWindow, 0, 10)
	for h := 8; h < 18; h++ {
		st := time.Date(parsed.Year(), parsed.Month(), parsed.Day(), h, 0, 0, 0, jakartaZone)
		slots = append(slots, SlotWindow{
			StartTime:   st.UTC(),
			EndTime:     st.Add(time.Hour).UTC(),
			IsAvailable: true,
		})
	}
	return slots[0].StartTime, slots[len(slots)-1].EndTime, slots, nil
}
