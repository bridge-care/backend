package admin_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/domain/admin"
	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/platform/ordersaga"
	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/internal/testutil/sagatest"
)

func TestAdminRefundsMetricsCursorLedgerAndAuditLogs(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	r, adminTok, _, auditSvc := setupAdminRouter(t, env)
	sagatest.StartRelay(t, env)
	ctx := context.Background()

	patientID := uuid.MustParse("60000000-0000-0000-0000-000000000006")
	doctorProvID := uuid.MustParse("21000000-0000-0000-0000-000000000002")
	nurseProvID := uuid.MustParse("31000000-0000-0000-0000-000000000003")

	consID := uuid.New()
	consOrder := "ORDER-TC-REF-" + consID.String()[:8]
	consAmt := decimal.NewFromInt(150000)
	_, err := env.PGPool.Exec(ctx, `
		INSERT INTO consultations (id, consultation_code, patient_id, doctor_id, max_duration_seconds, price, status)
		VALUES ($1, $2, $3, $4, 1800, $5, 'REQUIRES_REFUND')
	`, consID, "TC-REF-"+consID.String()[:8], patientID, doctorProvID, consAmt)
	if err != nil {
		t.Fatalf("insert refund consultation error: %v", err)
	}
	payConsID := uuid.New()
	_, err = env.PGPool.Exec(ctx, `
		INSERT INTO payments (id, order_id, consultation_id, gross_amount, currency, transaction_status, expiry_time)
		VALUES ($1, $2, $3, $4, 'IDR', 'SETTLEMENT', $5)
	`, payConsID, consOrder, consID, consAmt, time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatalf("insert refund consultation payment error: %v", err)
	}
	_, _ = env.PGPool.Exec(ctx, `
		INSERT INTO financial_ledger_entries (payment_id, order_id, entry_type, amount, balance_after, reason_code, description)
		VALUES ($1, $2, 'CREDIT', $3, $3, 'WAITING_ROOM_SLA_TIMEOUT', 'Waiting room timeout credit')
	`, payConsID, consOrder, consAmt)

	bkgID := uuid.New()
	bkgOrder := "ORDER-HC-REF-" + bkgID.String()[:8]
	bkgAmt := decimal.NewFromInt(200000)
	start := time.Now().UTC().Add(24 * time.Hour)
	_, err = env.PGPool.Exec(ctx, `
		INSERT INTO home_care_bookings (id, booking_code, patient_id, healthcare_provider_id, booking_period, service_address, service_latitude, service_longitude, base_price, total_price, status)
		VALUES ($1, $2, $3, $4, tstzrange($5, $6, '[)'), 'Jl. Sudirman', -6.2, 106.8, $7, $7, 'REQUIRES_REFUND')
	`, bkgID, "HC-REF-"+bkgID.String()[:8], patientID, nurseProvID, start, start.Add(time.Hour), bkgAmt)
	if err != nil {
		t.Fatalf("insert refund booking error: %v", err)
	}
	payBkgID := uuid.New()
	_, _ = env.PGPool.Exec(ctx, `
		INSERT INTO payments (id, order_id, booking_id, gross_amount, currency, transaction_status, expiry_time)
		VALUES ($1, $2, $3, $4, 'IDR', 'SETTLEMENT', $5)
	`, payBkgID, bkgOrder, bkgID, bkgAmt, time.Now().UTC().Add(time.Hour))
	_, _ = env.PGPool.Exec(ctx, `
		INSERT INTO financial_ledger_entries (payment_id, order_id, entry_type, amount, balance_after, reason_code, description)
		VALUES ($1, $2, 'CREDIT', $3, $3, 'LATE_SETTLEMENT_OVERLAP_REFUND', 'Overlap credit')
	`, payBkgID, bkgOrder, bkgAmt)

	recMetricsBefore := doAdminHTTP(t, r, http.MethodGet, "/api/v1/admin/metrics", nil, adminTok)
	if recMetricsBefore.Code != http.StatusOK {
		t.Fatalf("expected 200 metrics, got %d body=%s", recMetricsBefore.Code, recMetricsBefore.Body.String())
	}
	var metricsEnv struct {
		Data admin.OperationalMetrics `json:"data"`
	}
	_ = json.NewDecoder(recMetricsBefore.Body).Decode(&metricsEnv)
	if metricsEnv.Data.RequiresRefundCount != 2 || !metricsEnv.Data.LedgerBalance.Equal(decimal.NewFromInt(350000)) {
		t.Fatalf("unexpected metrics before refund: %+v", metricsEnv.Data)
	}

	sagatest.PublishFixture(t, env, ordersaga.Booking, bkgID)
	sagatest.PublishFixture(t, env, ordersaga.Consultation, consID)
	sagatest.WaitStatus(t, env, "BOOKING", bkgID, "REQUIRES_REFUND")
	sagatest.WaitStatus(t, env, "CONSULTATION", consID, "REQUIRES_REFUND")

	recRefCons := doAdminHTTP(t, r, http.MethodPost, "/api/v1/admin/refunds", admin.ProcessRefundRequest{
		OrderID: consOrder,
		Reason:  "Transfer manual BCA dikonfirmasi",
	}, adminTok)
	if recRefCons.Code != http.StatusOK {
		t.Fatalf("expected 200 refund consultation, got %d body=%s", recRefCons.Code, recRefCons.Body.String())
	}
	recRefBkg := doAdminHTTP(t, r, http.MethodPost, "/api/v1/admin/refunds", admin.ProcessRefundRequest{
		OrderID: bkgOrder,
		Reason:  "Transfer manual Mandiri dikonfirmasi",
	}, adminTok)
	if recRefBkg.Code != http.StatusOK {
		t.Fatalf("expected 200 refund booking, got %d body=%s", recRefBkg.Code, recRefBkg.Body.String())
	}
	if rec := doAdminHTTP(t, r, http.MethodPost, "/api/v1/admin/refunds", admin.ProcessRefundRequest{
		OrderID: consOrder,
		Reason:  "Replay test",
	}, adminTok); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 already refunded, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodPost, "/api/v1/admin/refunds", admin.ProcessRefundRequest{
		OrderID: "ORDER-UNKNOWN",
		Reason:  "Test",
	}, adminTok); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 unknown refund order, got %d", rec.Code)
	}

	sagatest.WaitStatus(t, env, "BOOKING", bkgID, "REFUNDED")
	sagatest.WaitStatus(t, env, "CONSULTATION", consID, "REFUNDED")

	recLedgerP1 := doAdminHTTP(t, r, http.MethodGet, "/api/v1/admin/ledger-entries?limit=2", nil, adminTok)
	if recLedgerP1.Code != http.StatusOK {
		t.Fatalf("expected 200 ledger page 1, got %d", recLedgerP1.Code)
	}
	var ledgerEnv struct {
		Data []admin.LedgerEntryItem `json:"data"`
		Meta struct {
			NextCursor string `json:"next_cursor"`
			HasMore    bool   `json:"has_more"`
		} `json:"meta"`
	}
	_ = json.NewDecoder(recLedgerP1.Body).Decode(&ledgerEnv)
	if len(ledgerEnv.Data) != 2 || !ledgerEnv.Meta.HasMore || ledgerEnv.Meta.NextCursor == "" {
		t.Fatalf("expected 2 ledger items + cursor on page 1, got len=%d meta=%+v", len(ledgerEnv.Data), ledgerEnv.Meta)
	}
	if rec := doAdminHTTP(t, r, http.MethodGet, "/api/v1/admin/ledger-entries?limit=2&cursor="+ledgerEnv.Meta.NextCursor, nil, adminTok); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 ledger page 2, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodGet, "/api/v1/admin/ledger-entries?cursor=invalid-cursor!", nil, adminTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 invalid cursor, got %d", rec.Code)
	}

	_ = auditSvc.Record(ctx, audit.Entry{
		ActorName: "Admin", UserRole: "ADMIN", Action: "MANUAL_CHECK",
		Description: "Audit log cursor test entry", EntityType: "SYSTEM", EntityID: uuid.NewString(),
	})
	if rec := doAdminHTTP(t, r, http.MethodGet, "/api/v1/admin/audit-logs?limit=2", nil, adminTok); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 audit logs, got %d", rec.Code)
	}
	assertAdminValidationBranches(t, r, adminTok)

	nilAuditSvc := admin.NewService(admin.NewRepository(env.PGPool), nil)
	if recs, _, more, err := nilAuditSvc.ListAuditLogs(ctx, admin.AuditLogFilter{Limit: 999}); err != nil || more || len(recs) != 0 {
		t.Fatalf("expected empty nil-audit logs, got len=%d more=%v err=%v", len(recs), more, err)
	}
}

func assertAdminValidationBranches(t *testing.T, r http.Handler, adminTok string) {
	t.Helper()
	if rec := doAdminHTTP(t, r, http.MethodGet, "/api/v1/admin/audit-logs?cursor=bad!", nil, adminTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad audit cursor, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodPatch, "/api/v1/admin/providers/bad-id/verify", nil, adminTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad provider uuid, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodPatch, "/api/v1/admin/providers/"+uuid.NewString()+"/verify", "bad", adminTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad verify JSON, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodPatch, "/api/v1/admin/providers/"+uuid.NewString()+"/verify", admin.VerifyProviderRequest{Status: "VERIFIED"}, adminTok); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 unknown provider verify, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodPost, "/api/v1/admin/services", "bad", adminTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad service JSON, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodPost, "/api/v1/admin/services", admin.UpsertServiceRequest{ServiceName: "Bad", Category: "HOME_CARE", BaseRate: decimal.NewFromInt(-1)}, adminTok); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 negative service base_rate, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodPost, "/api/v1/admin/services", admin.UpsertServiceRequest{ServiceName: "Zero", Category: "HOME_CARE", BaseRate: decimal.Zero}, adminTok); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 zero service base_rate, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodPut, "/api/v1/admin/services/"+uuid.NewString(), admin.UpsertServiceRequest{ServiceName: "X", Category: "HOME_CARE", BaseRate: decimal.NewFromInt(100)}, adminTok); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 unknown service update, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodDelete, "/api/v1/admin/services/"+uuid.NewString(), nil, adminTok); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 unknown service delete, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodPost, "/api/v1/admin/fleets", "bad", adminTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad fleet JSON, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodPost, "/api/v1/admin/fleets", admin.CreateFleetRequest{VehiclePlateNumber: "B 1234", ModelName: "Van", DriverID: "bad-id"}, adminTok); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 invalid driver uuid, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodPut, "/api/v1/admin/fleets/"+uuid.NewString(), admin.UpdateFleetRequest{}, adminTok); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 unknown fleet update, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodDelete, "/api/v1/admin/fleets/"+uuid.NewString(), nil, adminTok); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 unknown fleet deactivate, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodPost, "/api/v1/admin/refunds", "bad", adminTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad refund JSON, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodPost, "/api/v1/admin/refunds", admin.ProcessRefundRequest{}, adminTok); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 empty refund payload, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodPut, "/api/v1/admin/services/bad-id", nil, adminTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad service uuid, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodPut, "/api/v1/admin/services/"+uuid.NewString(), "bad", adminTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad service update JSON, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodDelete, "/api/v1/admin/services/bad-id", nil, adminTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad service delete uuid, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodPut, "/api/v1/admin/fleets/bad-id", nil, adminTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad fleet update uuid, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodPut, "/api/v1/admin/fleets/"+uuid.NewString(), "bad", adminTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad fleet update JSON, got %d", rec.Code)
	}
	badStatus := "DISPATCHED"
	if rec := doAdminHTTP(t, r, http.MethodPut, "/api/v1/admin/fleets/"+uuid.NewString(), admin.UpdateFleetRequest{OperationalStatus: &badStatus}, adminTok); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 DISPATCHED operational_status on update, got %d", rec.Code)
	}
	badDriverStr := "bad-id"
	if rec := doAdminHTTP(t, r, http.MethodPut, "/api/v1/admin/fleets/"+uuid.NewString(), admin.UpdateFleetRequest{DriverID: &badDriverStr}, adminTok); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 bad driver_id on fleet update, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodDelete, "/api/v1/admin/fleets/bad-id", nil, adminTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad fleet delete uuid, got %d", rec.Code)
	}
}

func TestAdminRefundRejectsPendingPaymentAndRevokesRejectedProvider(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	if err := database.SeedAll(context.Background(), env.PGPool); err != nil {
		t.Fatalf("seed db error: %v", err)
	}
	ctx := context.Background()
	revoker := &stubTokenRevoker{}
	svc := admin.NewService(admin.NewRepository(env.PGPool), nil)
	svc.SetTokenRevoker(revoker, time.Hour)

	patientID := uuid.MustParse("60000000-0000-0000-0000-000000000006")
	doctorProvID := uuid.MustParse("21000000-0000-0000-0000-000000000002")
	pendingConsID := uuid.New()
	pendingOrder := "ORDER-TC-PEND-" + pendingConsID.String()[:8]
	_, _ = env.PGPool.Exec(ctx, `
		INSERT INTO consultations (id, consultation_code, patient_id, doctor_id, max_duration_seconds, price, status)
		VALUES ($1, $2, $3, $4, 1800, 150000, 'REQUIRES_REFUND')
	`, pendingConsID, "TC-PEND-"+pendingConsID.String()[:8], patientID, doctorProvID)
	_, _ = env.PGPool.Exec(ctx, `
		INSERT INTO payments (id, order_id, consultation_id, gross_amount, currency, transaction_status, expiry_time)
		VALUES ($1, $2, $3, 150000, 'IDR', 'PENDING', NOW() + interval '1 hour')
	`, uuid.New(), pendingOrder, pendingConsID)

	if _, err := svc.ProcessRefund(ctx, admin.Actor{Role: "ADMIN"}, &admin.ProcessRefundRequest{
		OrderID: pendingOrder, Reason: "Attempt refund on unpaid order",
	}); err == nil {
		t.Fatalf("expected error refunding PENDING payment")
	}

	reason := "Dokumen tidak terbaca"
	_, err := svc.VerifyProvider(ctx, uuid.MustParse("31000000-0000-0000-0000-000000000033"), admin.Actor{Role: "ADMIN"}, &admin.VerifyProviderRequest{
		Status: "REJECTED", RejectionReason: &reason,
	})
	if err != nil || revoker.revokedUserID != "30000000-0000-0000-0000-000000000033" {
		t.Fatalf("expected rejected provider user tokens revoked, got uid=%q err=%v", revoker.revokedUserID, err)
	}
}
