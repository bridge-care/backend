package consultation_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/domain/consultation"
	"github.com/bridge-care/backend/internal/domain/payment"
	"github.com/bridge-care/backend/internal/platform/authz"
	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/platform/realtime"
	"github.com/bridge-care/backend/internal/testutil"
)

type stubPaymentInitiator struct{}

func (s *stubPaymentInitiator) CreateTransaction(_ context.Context, req *payment.CreateSnapTokenRequest) (*payment.CreateSnapTokenResponse, error) {
	return &payment.CreateSnapTokenResponse{
		OrderID:     req.OrderID,
		Token:       "snap-" + req.OrderID,
		RedirectURL: "https://app.sandbox.midtrans.com/snap/v2/vtweb/" + req.OrderID,
	}, nil
}

func (s *stubPaymentInitiator) CreateSnapTransaction(ctx context.Context, req *payment.CreateSnapTokenRequest) (*payment.CreateSnapTokenResponse, error) {
	return s.CreateTransaction(ctx, req)
}

type failingPaymentInitiator struct{}

func (f *failingPaymentInitiator) CreateSnapTransaction(_ context.Context, _ *payment.CreateSnapTokenRequest) (*payment.CreateSnapTokenResponse, error) {
	return nil, errors.New("gateway down")
}

func jakartaWeekdayDateTime(weekday time.Weekday, hour int) time.Time {
	loc := time.FixedZone("Asia/Jakarta", 7*3600)
	base := time.Now().In(loc).Add(24 * time.Hour)
	for base.Weekday() != weekday {
		base = base.Add(24 * time.Hour)
	}
	return time.Date(base.Year(), base.Month(), base.Day(), hour, 0, 0, 0, loc)
}

func TestScheduleValidationHelpers(t *testing.T) {
	if _, err := consultation.ParseScheduleDate("invalid"); !errors.Is(err, consultation.ErrValidation) {
		t.Fatalf("expected ErrValidation for bad date, got %v", err)
	}
	if _, err := consultation.ParseScheduleDate(""); err != nil {
		t.Fatalf("expected empty date to default today, got %v", err)
	}

	_, err := consultation.NormalizeAndValidateSchedules([]consultation.UpsertScheduleItem{})
	if !errors.Is(err, consultation.ErrValidation) {
		t.Fatalf("expected ErrValidation for empty schedules")
	}

	_, err = consultation.NormalizeAndValidateSchedules([]consultation.UpsertScheduleItem{
		{DayOfWeek: 1, StartTime: "09:00", EndTime: "12:00", MaxQuota: 5, IsActive: true},
		{DayOfWeek: 1, StartTime: "11:30", EndTime: "14:00", MaxQuota: 5, IsActive: true},
	})
	if !errors.Is(err, consultation.ErrValidation) {
		t.Fatalf("expected overlap ErrValidation, got %v", err)
	}

	norm, err := consultation.NormalizeAndValidateSchedules([]consultation.UpsertScheduleItem{
		{DayOfWeek: 2, StartTime: "08:00", EndTime: "10:00", MaxQuota: 4, IsActive: true},
	})
	if err != nil || norm[0].StartTime != "08:00:00" {
		t.Fatalf("unexpected normalization result: %+v err=%v", norm, err)
	}
}

func TestGetICEServersHMACAndFallback(t *testing.T) {
	userID := uuid.New()
	svcNoTurn := consultation.NewService(nil, nil, nil, nil, &config.Config{})
	stunOnly := svcNoTurn.GetICEServers(context.Background(), userID)
	if len(stunOnly) != 1 || stunOnly[0].Username != "" {
		t.Fatalf("expected STUN-only servers, got %+v", stunOnly)
	}

	secret := "coturn-shared-secret"
	svcTurn := consultation.NewService(nil, nil, nil, nil, &config.Config{
		TURNURLs:       []string{"turn:turn.bridgecare.local:3478?transport=udp"},
		TURNSecret:     secret,
		TURNTTLSeconds: 600,
	})
	servers := svcTurn.GetICEServers(context.Background(), userID)
	if len(servers) != 2 {
		t.Fatalf("expected STUN + TURN servers, got %d", len(servers))
	}
	turn := servers[1]
	if !strings.HasSuffix(turn.Username, ":"+userID.String()) {
		t.Fatalf("unexpected TURN username format: %s", turn.Username)
	}
	mac := hmac.New(sha1.New, []byte(secret))
	_, _ = mac.Write([]byte(turn.Username))
	expectedCred := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	if turn.Credential != expectedCred {
		t.Fatalf("TURN HMAC-SHA1 credential mismatch: expected %s got %s", expectedCred, turn.Credential)
	}
}

func TestConsultationHybridScheduleQuotaAndPayment(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	ctx := context.Background()
	if err := database.SeedAll(ctx, env.PGPool); err != nil {
		t.Fatalf("seed db error: %v", err)
	}

	doctorUserID := uuid.MustParse("20000000-0000-0000-0000-000000000002")
	doctorProviderID := uuid.MustParse("21000000-0000-0000-0000-000000000002")
	patientID := uuid.MustParse("60000000-0000-0000-0000-000000000006")

	cfg := &config.Config{MidtransServerKey: "test-key"}
	paySvc := payment.NewService(payment.NewRepository(env.PGPool), cfg, env.RedisClient, &stubPaymentInitiator{})
	svc := consultation.NewService(consultation.NewRepository(env.PGPool), env.RedisClient, paySvc, realtime.NewBroker(env.RedisClient), cfg)

	docSub := authz.Subject{UserID: doctorUserID, ProviderID: &doctorProviderID, Role: "DOCTOR", IsVerified: true}
	_, err := svc.UpdateMySchedules(ctx, docSub, &consultation.UpsertDoctorSchedulesRequest{
		Schedules: []consultation.UpsertScheduleItem{
			{DayOfWeek: int(time.Monday), StartTime: "09:00", EndTime: "12:00", MaxQuota: 2, IsActive: true},
		},
	})
	if err != nil {
		t.Fatalf("update schedules error: %v", err)
	}

	mondayTen := jakartaWeekdayDateTime(time.Monday, 10)
	mondayNight := jakartaWeekdayDateTime(time.Monday, 21)

	if _, err := svc.CreateConsultation(ctx, patientID, &consultation.CreateConsultationRequest{
		DoctorID: doctorProviderID, ScheduledStart: &mondayNight,
	}); !errors.Is(err, consultation.ErrDoctorUnavailable) {
		t.Fatalf("expected ErrDoctorUnavailable outside schedule, got %v", err)
	}

	var okCount, quotaErrCount int64
	var wg sync.WaitGroup
	barrier := make(chan struct{})
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-barrier
			slot := mondayTen.Add(time.Duration(idx) * time.Minute)
			res, cErr := svc.CreateConsultation(ctx, patientID, &consultation.CreateConsultationRequest{
				DoctorID: doctorProviderID, ScheduledStart: &slot,
			})
			if cErr == nil && res != nil {
				if !res.Price.Equal(decimal.NewFromInt(150000)) {
					t.Errorf("expected doctor rate 150000, got %s", res.Price.String())
				}
				atomic.AddInt64(&okCount, 1)
			} else if errors.Is(cErr, consultation.ErrQuotaExceeded) {
				atomic.AddInt64(&quotaErrCount, 1)
			}
		}(i)
	}
	close(barrier)
	wg.Wait()

	if okCount != 2 || quotaErrCount != 4 {
		t.Fatalf("expected 2 succeeded and 4 quota exceeded, got ok=%d quota=%d", okCount, quotaErrCount)
	}

	schedules, err := svc.GetDoctorSchedules(ctx, doctorProviderID, mondayTen.Format("2006-01-02"))
	if err != nil || len(schedules) != 1 || schedules[0].BookedCount != 2 || schedules[0].RemainingQuota != 0 {
		t.Fatalf("unexpected remaining quota after 2 bookings: %+v err=%v", schedules, err)
	}

	failSvc := consultation.NewService(consultation.NewRepository(env.PGPool), env.RedisClient, &failingPaymentInitiator{}, nil, cfg)
	if _, err := failSvc.UpdateMySchedules(ctx, docSub, &consultation.UpsertDoctorSchedulesRequest{
		Schedules: []consultation.UpsertScheduleItem{
			{DayOfWeek: int(time.Tuesday), StartTime: "09:00", EndTime: "12:00", MaxQuota: 3, IsActive: true},
		},
	}); err != nil {
		t.Fatalf("update tuesday schedule error: %v", err)
	}
	tueTen := jakartaWeekdayDateTime(time.Tuesday, 10)
	if _, err := failSvc.CreateConsultation(ctx, patientID, &consultation.CreateConsultationRequest{
		DoctorID: doctorProviderID, ScheduledStart: &tueTen,
	}); err == nil {
		t.Fatalf("expected error when snap payment fails")
	}
}
