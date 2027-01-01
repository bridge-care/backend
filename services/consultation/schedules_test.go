package consultation

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/authz"
)

func TestScheduleHelpersAndAccessValidators(t *testing.T) {
	if _, _, err := ParseClockTime("bad"); err == nil {
		t.Fatalf("expected error on invalid clock format")
	}
	norm, sec, err := ParseClockTime("09:30")
	if err != nil || norm != "09:30:00" || sec != 9*3600+30*60 {
		t.Fatalf("unexpected ParseClockTime result norm=%s sec=%d err=%v", norm, sec, err)
	}

	cases := [][]UpsertScheduleItem{
		{},
		{{DayOfWeek: 7, StartTime: "08:00", EndTime: "10:00", MaxQuota: 5}},
		{{DayOfWeek: 1, StartTime: "08:00", EndTime: "10:00", MaxQuota: 0}},
		{{DayOfWeek: 1, StartTime: "bad", EndTime: "10:00", MaxQuota: 5}},
		{{DayOfWeek: 1, StartTime: "08:00", EndTime: "bad", MaxQuota: 5}},
		{{DayOfWeek: 1, StartTime: "10:00", EndTime: "09:00", MaxQuota: 5}},
		{
			{DayOfWeek: 1, StartTime: "08:00", EndTime: "12:00", MaxQuota: 5},
			{DayOfWeek: 1, StartTime: "11:00", EndTime: "14:00", MaxQuota: 5},
		},
	}
	for i, tc := range cases {
		if _, err := NormalizeAndValidateSchedules(tc); err == nil {
			t.Fatalf("expected validation error for case %d", i)
		}
	}

	if _, _, err := WindowUTCBounds(time.Now(), "bad", "10:00"); err == nil {
		t.Fatalf("expected WindowUTCBounds start error")
	}
	if _, _, err := WindowUTCBounds(time.Now(), "09:00", "bad"); err == nil {
		t.Fatalf("expected WindowUTCBounds end error")
	}
	if st, en, err := WindowUTCBounds(time.Now(), "09:00", "17:00"); err != nil || !en.After(st) {
		t.Fatalf("expected valid UTC window bounds, got st=%v en=%v err=%v", st, en, err)
	}

	ScheduleSessionTimers(context.Background(), nil, uuid.New(), time.Now(), 1800)
	RemoveSessionTimers(context.Background(), nil, uuid.New())

	patID := uuid.New()
	docProvID := uuid.New()
	c := &Consultation{ID: uuid.New(), PatientID: patID, DoctorID: docProvID, Status: "PAID_WAITING_DOCTOR", MaxDurationSeconds: 1800}

	if err := authorizeAccess(authz.Subject{Role: "ADMIN"}, c); err != nil {
		t.Fatalf("expected admin access, got %v", err)
	}
	if err := authorizeAccess(authz.Subject{UserID: patID, Role: "PATIENT"}, c); err != nil {
		t.Fatalf("expected owner patient access, got %v", err)
	}
	if err := authorizeAccess(authz.Subject{Role: "NURSE"}, c); err != authz.ErrAccessDenied {
		t.Fatalf("expected ErrAccessDenied for nurse, got %v", err)
	}
	if err := authorizeDoctorOwner(authz.Subject{Role: "PATIENT"}, c); err != authz.ErrAccessDenied {
		t.Fatalf("expected ErrAccessDenied for non-doctor, got %v", err)
	}
	if err := authorizeDoctorOwner(authz.Subject{Role: "DOCTOR", IsVerified: false}, c); err != authz.ErrUnverifiedProvider {
		t.Fatalf("expected ErrUnverifiedProvider, got %v", err)
	}
	otherProv := uuid.New()
	if err := authorizeDoctorOwner(authz.Subject{Role: "DOCTOR", IsVerified: true, ProviderID: &otherProv}, c); err != authz.ErrUnassignedProvider {
		t.Fatalf("expected ErrUnassignedProvider, got %v", err)
	}
	if isWithinSummaryGraceWindow(c, time.Now()) {
		t.Fatalf("expected false grace window when not ACTIVE")
	}
	now := time.Now().UTC()
	started := now.Add(-1790 * time.Second)
	c.Status = "ACTIVE"
	c.ActualStartedAt = &started
	if !isWithinSummaryGraceWindow(c, now) {
		t.Fatalf("expected true grace window 10s before expiry")
	}
}
