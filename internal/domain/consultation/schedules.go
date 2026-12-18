package consultation

import (
	"context"
	"fmt"
	"hash/fnv"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/bridge-care/backend/internal/platform/authz"
)

var jakartaZone = time.FixedZone("Asia/Jakarta", 7*3600)

type scheduleInterval struct {
	item     UpsertScheduleItem
	startSec int
	endSec   int
}

func ParseScheduleDate(raw string) (time.Time, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		now := time.Now().In(jakartaZone)
		return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, jakartaZone), nil
	}
	parsed, err := time.ParseInLocation("2006-01-02", trimmed, jakartaZone)
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: date must be formatted as YYYY-MM-DD", ErrValidation)
	}
	return parsed, nil
}

func ParseClockTime(raw string) (string, int, error) {
	trimmed := strings.TrimSpace(raw)
	layouts := []string{"15:04:05", "15:04"}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, trimmed); err == nil {
			sec := t.Hour()*3600 + t.Minute()*60 + t.Second()
			return t.Format("15:04:05"), sec, nil
		}
	}
	return "", 0, fmt.Errorf("%w: time must be formatted as HH:MM or HH:MM:SS", ErrValidation)
}

func NormalizeAndValidateSchedules(items []UpsertScheduleItem) ([]UpsertScheduleItem, error) {
	if len(items) == 0 {
		return nil, fmt.Errorf("%w: schedules cannot be empty", ErrValidation)
	}

	byDay := make(map[int][]scheduleInterval)
	normalized := make([]UpsertScheduleItem, 0, len(items))
	for _, item := range items {
		if item.DayOfWeek < 0 || item.DayOfWeek > 6 {
			return nil, fmt.Errorf("%w: day_of_week must be between 0 and 6", ErrValidation)
		}
		if item.MaxQuota <= 0 {
			return nil, fmt.Errorf("%w: max_quota must be greater than zero", ErrValidation)
		}
		startNorm, startSec, err := ParseClockTime(item.StartTime)
		if err != nil {
			return nil, err
		}
		endNorm, endSec, err := ParseClockTime(item.EndTime)
		if err != nil {
			return nil, err
		}
		if endSec <= startSec {
			return nil, fmt.Errorf("%w: end_time must be after start_time", ErrValidation)
		}
		clean := UpsertScheduleItem{
			DayOfWeek: item.DayOfWeek,
			StartTime: startNorm,
			EndTime:   endNorm,
			MaxQuota:  item.MaxQuota,
			IsActive:  item.IsActive,
		}
		byDay[item.DayOfWeek] = append(byDay[item.DayOfWeek], scheduleInterval{
			item: clean, startSec: startSec, endSec: endSec,
		})
		normalized = append(normalized, clean)
	}

	if err := checkDayOverlaps(byDay); err != nil {
		return nil, err
	}
	return normalized, nil
}

func checkDayOverlaps(byDay map[int][]scheduleInterval) error {
	for _, list := range byDay {
		sort.Slice(list, func(i, j int) bool {
			return list[i].startSec < list[j].startSec
		})
		for i := 1; i < len(list); i++ {
			if list[i].startSec < list[i-1].endSec {
				return fmt.Errorf("%w: overlapping doctor schedule windows on day %d", ErrValidation, list[i].item.DayOfWeek)
			}
		}
	}
	return nil
}

func WindowUTCBounds(targetDateJakarta time.Time, startClock, endClock string) (time.Time, time.Time, error) {
	_, startSec, err := ParseClockTime(startClock)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	_, endSec, err := ParseClockTime(endClock)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	localDay := time.Date(targetDateJakarta.Year(), targetDateJakarta.Month(), targetDateJakarta.Day(), 0, 0, 0, 0, jakartaZone)
	startUTC := localDay.Add(time.Duration(startSec) * time.Second).UTC()
	endUTC := localDay.Add(time.Duration(endSec) * time.Second).UTC()
	return startUTC, endUTC, nil
}

func DoctorQuotaLockKey(doctorID uuid.UUID, targetDateJakarta time.Time) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(doctorID.String() + ":" + targetDateJakarta.In(jakartaZone).Format("2006-01-02")))
	val := h.Sum64() & 0x7fffffffffffffff
	return int64(val)
}

func ScheduleSessionTimers(ctx context.Context, redisClient *redis.Client, id uuid.UUID, startedAt time.Time, maxDuration int) {
	if redisClient == nil {
		return
	}
	if maxDuration <= 0 {
		maxDuration = 1800
	}
	warnLead := 60
	if maxDuration <= 60 {
		warnLead = maxDuration / 2
		if warnLead < 1 {
			warnLead = 1
		}
	}
	warnScore := float64(startedAt.UTC().Add(time.Duration(maxDuration-warnLead) * time.Second).Unix())
	termScore := float64(startedAt.UTC().Add(time.Duration(maxDuration) * time.Second).Unix())
	member := id.String()
	_ = redisClient.ZAddNX(ctx, WarningScheduleZSetKey, redis.Z{Score: warnScore, Member: member}).Err()
	_ = redisClient.ZAddNX(ctx, TerminationScheduleZSetKey, redis.Z{Score: termScore, Member: member}).Err()
}

func RemoveSessionTimers(ctx context.Context, redisClient *redis.Client, id uuid.UUID) {
	if redisClient == nil {
		return
	}
	member := id.String()
	_ = redisClient.ZRem(ctx, WarningScheduleZSetKey, member).Err()
	_ = redisClient.ZRem(ctx, TerminationScheduleZSetKey, member).Err()
}

func authorizeAccess(sub authz.Subject, c *Consultation) error {
	switch sub.Role {
	case "ADMIN":
		return nil
	case "PATIENT":
		if c.PatientID == sub.UserID {
			return nil
		}
		return authz.ErrAccessDenied
	case "DOCTOR":
		if sub.ProviderID != nil && *sub.ProviderID == c.DoctorID {
			return nil
		}
		return authz.ErrAccessDenied
	default:
		return authz.ErrAccessDenied
	}
}

func authorizeDoctorOwner(sub authz.Subject, c *Consultation) error {
	if sub.Role != "DOCTOR" {
		return authz.ErrAccessDenied
	}
	if !sub.IsVerified {
		return authz.ErrUnverifiedProvider
	}
	if sub.ProviderID == nil || *sub.ProviderID != c.DoctorID {
		return authz.ErrUnassignedProvider
	}
	return nil
}

func isWithinSummaryGraceWindow(c *Consultation, now time.Time) bool {
	if c.Status != "ACTIVE" || c.ActualStartedAt == nil {
		return false
	}
	graceStart := c.ActualStartedAt.UTC().Add(time.Duration(c.MaxDurationSeconds-15) * time.Second)
	return !now.UTC().Before(graceStart)
}
