package audit_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/testutil"
)

func TestNarrativeFormatters(t *testing.T) {
	bDesc := audit.FormatBookingCreated("Budi", "Perawatan Luka", "Ns. Ratna")
	if !strings.Contains(bDesc, "Budi") || !strings.Contains(bDesc, "Perawatan Luka") || !strings.Contains(bDesc, "Ns. Ratna") {
		t.Fatalf("unexpected booking narrative: %s", bDesc)
	}

	pDesc := audit.FormatPaymentSettled("Siti", decimal.NewFromInt(150000), "ORDER-123")
	if !strings.Contains(pDesc, "Siti") || !strings.Contains(pDesc, "ORDER-123") {
		t.Fatalf("unexpected payment narrative: %s", pDesc)
	}

	nDesc := audit.FormatNakesVerified("Admin", "Ns. Ratna", "NURSE")
	if !strings.Contains(nDesc, "STR/SIP") || !strings.Contains(nDesc, "Ns. Ratna") {
		t.Fatalf("unexpected nakes verified narrative: %s", nDesc)
	}

	aDesc := audit.FormatAmbulanceDispatched("Bambang", "AMB-01", "Jl. Sudirman No. 10")
	if !strings.Contains(aDesc, "AMB-01") || !strings.Contains(aDesc, "Jl. Sudirman No. 10") {
		t.Fatalf("unexpected ambulance narrative: %s", aDesc)
	}

	cDesc := audit.FormatConsultationCompleted("dr. Andi", "Siti")
	if !strings.Contains(cDesc, "dr. Andi") || !strings.Contains(cDesc, "Siti") {
		t.Fatalf("unexpected consultation narrative: %s", cDesc)
	}

	rDesc := audit.FormatProviderRejected("Admin", "Ns. Sinta", "Dokumen kadaluarsa")
	if !strings.Contains(rDesc, "Ns. Sinta") || !strings.Contains(rDesc, "Dokumen kadaluarsa") {
		t.Fatalf("unexpected rejection narrative: %s", rDesc)
	}

	refDesc := audit.FormatRefundCompleted("Admin", "ORDER-999", decimal.NewFromInt(200000))
	if !strings.Contains(refDesc, "ORDER-999") || !strings.Contains(refDesc, "DEBIT") {
		t.Fatalf("unexpected refund narrative: %s", refDesc)
	}

	svcDesc := audit.FormatServiceMutated("Admin", "mengubah", "Perawatan Luka")
	fltDesc := audit.FormatFleetMutated("Admin", "mendaftarkan", "B 1234 XYZ")
	if !strings.Contains(svcDesc, "Perawatan Luka") || !strings.Contains(fltDesc, "B 1234 XYZ") {
		t.Fatalf("unexpected catalog/fleet narrative: %s %s", svcDesc, fltDesc)
	}
}

func TestAuditServiceRecordAndListCursor(t *testing.T) {
	ctx := context.Background()
	nilSvc := audit.NewAuditService(nil)
	if err := nilSvc.Record(ctx, audit.Entry{Action: "TEST"}); err != nil {
		t.Fatalf("expected nil error on nil db record, got %v", err)
	}
	if recs, err := nilSvc.List(ctx, 10, 0); err != nil || len(recs) != 0 {
		t.Fatalf("expected empty list on nil db, got %v err=%v", recs, err)
	}
	if recs, more, err := nilSvc.ListCursor(ctx, audit.CursorFilter{}); err != nil || more || len(recs) != 0 {
		t.Fatalf("expected empty cursor list on nil db, got %v more=%v err=%v", recs, more, err)
	}

	env := testutil.SetupTestEnv(t)
	svc := audit.NewAuditService(env.PGPool)
	for i := 0; i < 3; i++ {
		if err := svc.Record(ctx, audit.Entry{
			ActorName:   strings.Repeat("A", 120),
			UserRole:    "ADMIN",
			Action:      "TEST_CURSOR_ACTION_LONG_STRING_VALUE",
			Description: "Cursor test entry",
			EntityType:  "SYSTEM",
			EntityID:    uuid.NewString(),
			Changes:     map[string]any{"idx": i},
			IPAddress:   "127.0.0.1",
			UserAgent:   "go-test",
		}); err != nil {
			t.Fatalf("record audit entry error: %v", err)
		}
		time.Sleep(5 * time.Millisecond)
	}

	page1, hasMore, err := svc.ListCursor(ctx, audit.CursorFilter{EntityType: "SYSTEM", Limit: 2})
	if err != nil || len(page1) != 2 || !hasMore {
		t.Fatalf("expected 2 entries with hasMore=true, got len=%d hasMore=%v err=%v", len(page1), hasMore, err)
	}
	last := page1[len(page1)-1]
	page2, hasMore2, err := svc.ListCursor(ctx, audit.CursorFilter{EntityType: "SYSTEM", CursorTime: &last.CreatedAt, CursorID: &last.ID, Limit: 2})
	if err != nil || len(page2) != 1 || hasMore2 {
		t.Fatalf("expected 1 entry on page 2 with hasMore=false, got len=%d hasMore=%v err=%v", len(page2), hasMore2, err)
	}
	svc.RecordAsync(audit.Entry{ActorName: "Async", UserRole: "SYSTEM", Action: "ASYNC_EVENT", Description: "Async log", EntityType: "SYSTEM", EntityID: "1"})
	time.Sleep(100 * time.Millisecond)
	if all, err := svc.List(ctx, 10, 0); err != nil || len(all) < 3 {
		t.Fatalf("expected >= 3 audit entries via List, got len=%d err=%v", len(all), err)
	}
}
