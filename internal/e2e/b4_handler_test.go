package e2e_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/domain/ambulance"
	"github.com/bridge-care/backend/internal/domain/auth"
	"github.com/bridge-care/backend/internal/domain/booking"
	"github.com/bridge-care/backend/internal/domain/payment"
	"github.com/bridge-care/backend/internal/domain/reporting"
	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/platform/ordersaga"
	"github.com/bridge-care/backend/internal/platform/token/tokentest"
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
	if err := pgx.BeginFunc(ctx, env.PGPool, func(tx pgx.Tx) error {
		return payment.NewRepository(env.PGPool).AppendChainedLedgerTx(ctx, tx, &payConsID, consOrder, "CREDIT", consAmt, "PAYMENT_SETTLEMENT", "")
	}); err != nil {
		t.Fatal(err)
	}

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
	if err := pgx.BeginFunc(ctx, env.PGPool, func(tx pgx.Tx) error {
		return payment.NewRepository(env.PGPool).AppendChainedLedgerTx(ctx, tx, &payBkgID, bkgOrder, "CREDIT", bkgAmt, "PAYMENT_SETTLEMENT", "")
	}); err != nil {
		t.Fatal(err)
	}

	sagatest.PublishFixture(t, env, ordersaga.Booking, bkgID)
	sagatest.PublishFixture(t, env, ordersaga.Consultation, consID)
	sagatest.WaitStatus(t, env, "BOOKING", bkgID, "REQUIRES_REFUND")
	sagatest.WaitStatus(t, env, "CONSULTATION", consID, "REQUIRES_REFUND")
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		m, err := reporting.NewRepository(env.PGPool).GetOperationalMetrics(ctx)
		return err == nil && m.RequiresRefundCount == 2 && m.LedgerBalance.Equal(decimal.NewFromInt(350000)), err
	})
	recMetricsBefore := doAdminHTTP(t, r, http.MethodGet, "/api/v1/admin/metrics", nil, adminTok)
	if recMetricsBefore.Code != http.StatusOK {
		t.Fatalf("expected 200 metrics, got %d body=%s", recMetricsBefore.Code, recMetricsBefore.Body.String())
	}
	var metricsEnv struct {
		Data reporting.OperationalMetrics `json:"data"`
	}
	_ = json.NewDecoder(recMetricsBefore.Body).Decode(&metricsEnv)
	if metricsEnv.Data.RequiresRefundCount != 2 || !metricsEnv.Data.LedgerBalance.Equal(decimal.NewFromInt(350000)) {
		t.Fatalf("unexpected metrics before refund: %+v", metricsEnv.Data)
	}

	recRefCons := doAdminHTTP(t, r, http.MethodPost, "/api/v1/admin/refunds", payment.ProcessRefundRequest{
		OrderID: consOrder,
		Reason:  "Transfer manual BCA dikonfirmasi",
	}, adminTok)
	if recRefCons.Code != http.StatusOK {
		t.Fatalf("expected 200 refund consultation, got %d body=%s", recRefCons.Code, recRefCons.Body.String())
	}
	recRefBkg := doAdminHTTP(t, r, http.MethodPost, "/api/v1/admin/refunds", payment.ProcessRefundRequest{
		OrderID: bkgOrder,
		Reason:  "Transfer manual Mandiri dikonfirmasi",
	}, adminTok)
	if recRefBkg.Code != http.StatusOK {
		t.Fatalf("expected 200 refund booking, got %d body=%s", recRefBkg.Code, recRefBkg.Body.String())
	}
	if rec := doAdminHTTP(t, r, http.MethodPost, "/api/v1/admin/refunds", payment.ProcessRefundRequest{
		OrderID: consOrder,
		Reason:  "Replay test",
	}, adminTok); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 already refunded, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodPost, "/api/v1/admin/refunds", payment.ProcessRefundRequest{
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
		Data []payment.LedgerEntryItem `json:"data"`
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
		UserRole: "ADMIN", Action: "MANUAL_CHECK",
		EntityType: "SYSTEM", EntityID: uuid.NewString(),
	})
	if rec := doAdminHTTP(t, r, http.MethodGet, "/api/v1/admin/audit-logs?limit=2", nil, adminTok); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 audit logs, got %d", rec.Code)
	}
	assertAdminValidationBranches(t, r, adminTok)

}

func assertAdminValidationBranches(t *testing.T, r http.Handler, adminTok string) {
	t.Helper()
	for _, route := range []struct {
		method, path string
		body         any
	}{
		{"PATCH", "providers/" + uuid.NewString() + "/verify", auth.VerifyProviderRequest{Status: "invalid"}},
		{"POST", "services", booking.UpsertServiceRequest{}},
		{"POST", "fleets", ambulance.CreateFleetRequest{}},
		{"POST", "refunds", payment.ProcessRefundRequest{}},
	} {
		if rec := doAdminHTTP(t, r, route.method, "/api/v1/admin/"+route.path, route.body, adminTok); rec.Code != 422 || !strings.Contains(rec.Body.String(), `"message":"validation failed: `) {
			t.Errorf("legacy validation envelope changed: %s %d %s", route.path, rec.Code, rec.Body)
		}
	}
	if rec := doAdminHTTP(t, r, http.MethodGet, "/api/v1/admin/audit-logs?cursor=bad!", nil, adminTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad audit cursor, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodPatch, "/api/v1/admin/providers/bad-id/verify", nil, adminTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad provider uuid, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodPatch, "/api/v1/admin/providers/"+uuid.NewString()+"/verify", "bad", adminTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad verify JSON, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodPatch, "/api/v1/admin/providers/"+uuid.NewString()+"/verify", auth.VerifyProviderRequest{Status: "VERIFIED"}, adminTok); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 unknown provider verify, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodPost, "/api/v1/admin/services", "bad", adminTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad service JSON, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodPost, "/api/v1/admin/services", booking.UpsertServiceRequest{ServiceName: "Bad", Category: "HOME_CARE", BaseRate: decimal.NewFromInt(-1)}, adminTok); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 negative service base_rate, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodPost, "/api/v1/admin/services", booking.UpsertServiceRequest{ServiceName: "Zero", Category: "HOME_CARE", BaseRate: decimal.Zero}, adminTok); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 zero service base_rate, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodPut, "/api/v1/admin/services/"+uuid.NewString(), booking.UpsertServiceRequest{ServiceName: "X", Category: "HOME_CARE", BaseRate: decimal.NewFromInt(100)}, adminTok); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 unknown service update, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodDelete, "/api/v1/admin/services/"+uuid.NewString(), nil, adminTok); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 unknown service delete, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodPost, "/api/v1/admin/fleets", "bad", adminTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad fleet JSON, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodPost, "/api/v1/admin/fleets", ambulance.CreateFleetRequest{VehiclePlateNumber: "B 1234", ModelName: "Van", DriverID: "bad-id"}, adminTok); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 invalid driver uuid, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodPut, "/api/v1/admin/fleets/"+uuid.NewString(), ambulance.UpdateFleetRequest{}, adminTok); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 unknown fleet update, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodDelete, "/api/v1/admin/fleets/"+uuid.NewString(), nil, adminTok); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 unknown fleet deactivate, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodPost, "/api/v1/admin/refunds", "bad", adminTok); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad refund JSON, got %d", rec.Code)
	}
	if rec := doAdminHTTP(t, r, http.MethodPost, "/api/v1/admin/refunds", payment.ProcessRefundRequest{}, adminTok); rec.Code != http.StatusUnprocessableEntity {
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
	if rec := doAdminHTTP(t, r, http.MethodPut, "/api/v1/admin/fleets/"+uuid.NewString(), ambulance.UpdateFleetRequest{OperationalStatus: &badStatus}, adminTok); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 DISPATCHED operational_status on update, got %d", rec.Code)
	}
	badDriverStr := "bad-id"
	if rec := doAdminHTTP(t, r, http.MethodPut, "/api/v1/admin/fleets/"+uuid.NewString(), ambulance.UpdateFleetRequest{DriverID: &badDriverStr}, adminTok); rec.Code != http.StatusUnprocessableEntity {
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
	signer, _ := tokentest.New(t)
	cfg := &config.Config{RefreshTokenExpiryDays: 7}
	identity := auth.NewService(auth.NewRepository(env.PGPool), cfg, env.RedisClient, signer)
	pay := payment.NewService(payment.NewRepository(env.PGPool), cfg, env.RedisClient)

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

	if _, err := pay.ProcessRefund(ctx, audit.Actor{Role: "ADMIN"}, &payment.ProcessRefundRequest{
		OrderID: pendingOrder, Reason: "Attempt refund on unpaid order",
	}); err == nil {
		t.Fatalf("expected error refunding PENDING payment")
	}

	reason := "Dokumen tidak terbaca"
	_, err := identity.VerifyProvider(ctx, uuid.MustParse("31000000-0000-0000-0000-000000000033"), audit.Actor{Role: "ADMIN"}, &auth.VerifyProviderRequest{
		Status: "REJECTED", RejectionReason: &reason,
	})
	if err != nil {
		t.Fatal(err)
	}
	revoked, err := identity.IsUserTokenRevoked(ctx, "30000000-0000-0000-0000-000000000033", time.Time{})
	if err != nil || !revoked {
		t.Fatalf("expected rejected provider user tokens revoked: %v", err)
	}
}
