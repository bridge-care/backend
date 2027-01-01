package e2e_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/domain/ambulance"
	"github.com/bridge-care/backend/internal/domain/auth"
	"github.com/bridge-care/backend/internal/domain/booking"
	"github.com/bridge-care/backend/internal/domain/consultation"
	"github.com/bridge-care/backend/internal/domain/payment"
	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/platform/authz"
	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/events"
	"github.com/bridge-care/backend/internal/platform/ordersaga"
	"github.com/bridge-care/backend/internal/platform/republish"
	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/internal/testutil/sagatest"
	"github.com/bridge-care/backend/services/notification"
	"github.com/bridge-care/backend/services/reporting"
)

func TestReportingMatchesSourcesAndRebuilds(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	r, admin, patient, _ := setupAdminRouter(t, env)
	ctx := t.Context()
	for _, route := range []struct{ method, path string }{{"GET", "providers"}, {"PATCH", "providers/" + uuid.NewString() + "/verify"}, {"GET", "services"}, {"POST", "services"}, {"PUT", "services/" + uuid.NewString()}, {"DELETE", "services/" + uuid.NewString()}, {"GET", "fleets"}, {"POST", "fleets"}, {"PUT", "fleets/" + uuid.NewString()}, {"DELETE", "fleets/" + uuid.NewString()}, {"GET", "ledger-entries"}, {"POST", "refunds"}, {"GET", "metrics"}, {"GET", "audit-logs"}} {
		if rec := doAdminHTTP(t, r, route.method, "/api/v1/admin/"+route.path, nil, patient); rec.Code != http.StatusForbidden {
			t.Errorf("%s %s allows non-admin: %d", route.method, route.path, rec.Code)
		}
	}
	sagatest.StartRelay(t, env)
	cfg := &config.Config{}
	start := tomorrowJakartaHour(12)
	book, _ := insertE2EBookingPayment(ctx, t, env, sagaPatient, sagaProvider, start, start.Add(time.Hour), decimal.NewFromInt(150000), "CONFIRMED")
	bookingSvc := booking.NewService(booking.NewRepository(env.PGPool), env.RedisClient, nil)
	actor := authz.Subject{Role: "ADMIN", UserID: uuid.MustParse("10000000-0000-0000-0000-000000000001")}
	if _, err := bookingSvc.MutateBookingStatus(ctx, actor, book, "IN_TRANSIT"); err != nil {
		t.Fatal(err)
	}
	cons := uuid.New()
	if _, err := env.PGPool.Exec(ctx, `INSERT INTO consultations (id,consultation_code,patient_id,doctor_id,price,status) VALUES ($1,'B4-C',$2,'21000000-0000-0000-0000-000000000002',150000,'PAID_WAITING_DOCTOR')`, cons, sagaPatient); err != nil {
		t.Fatal(err)
	}
	consult := consultation.NewService(consultation.NewRepository(env.PGPool), env.RedisClient, nil, nil, cfg)
	if err := consult.EngageSession(ctx, cons); err != nil {
		t.Fatal(err)
	}
	if rec := doAdminHTTP(t, r, "PATCH", "/api/v1/admin/providers/31000000-0000-0000-0000-000000000033/verify", auth.VerifyProviderRequest{Status: "VERIFIED"}, admin); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	mode := "MAINTENANCE"
	if rec := doAdminHTTP(t, r, "PUT", "/api/v1/admin/fleets/41000000-0000-0000-0000-000000000004", ambulance.UpdateFleetRequest{OperationalStatus: &mode}, admin); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	ambSvc := ambulance.NewService(ambulance.NewRepository(env.PGPool), env.RedisClient, nil, nil, cfg)
	ride, err := ambSvc.CreateRequest(ctx, sagaPatient, &ambulance.CreateAmbulanceRequest{PickupAddress: "alamat pribadi", PickupLatitude: -6.21, PickupLongitude: 106.81})
	if err != nil || ride.Status != "FLEET_ASSIGNED" || ride.AssignedFleet == nil {
		t.Fatalf("real fleet assignment: %+v %v", ride, err)
	}
	sagatest.WaitStatus(t, env, "AMBULANCE", ride.RequestID, "FLEET_ASSIGNED")
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		var assigned bool
		err := env.PGPool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM reporting_fleets WHERE id=$1 AND operational_status='ASSIGNED')`, ride.AssignedFleet.FleetID).Scan(&assigned)
		return assigned, err
	})
	if got, err := readMetrics(t, r, admin); err != nil || got.DispatchedFleets != 1 {
		t.Errorf("ASSIGNED active fleet must count as dispatched: %+v %v", got, err)
	}
	for _, status := range []string{"EN_ROUTE_PICKUP", "ON_SCENE"} {
		if _, err := ambSvc.UpdateStatus(ctx, actor, ride.RequestID, status); err != nil {
			t.Fatal(err)
		}
	}
	refundAmount := decimal.NewFromInt(50000)
	refundBook, refundOrder := insertE2EBookingPayment(ctx, t, env, sagaPatient, sagaProvider, start.Add(time.Hour), start.Add(2*time.Hour), refundAmount, "REQUIRES_REFUND")
	repo := payment.NewRepository(env.PGPool)
	retainedBalance := decimal.NewFromInt(150000)
	if err := pgx.BeginFunc(ctx, env.PGPool, func(tx pgx.Tx) error {
		return repo.AppendChainedLedgerTx(ctx, tx, nil, "B4-RETAINED", "CREDIT", retainedBalance, "PAYMENT_SETTLEMENT", "")
	}); err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, env.PGPool, func(tx pgx.Tx) error {
		var id uuid.UUID
		if err := tx.QueryRow(ctx, `UPDATE payments SET transaction_status='SETTLEMENT' WHERE order_id=$1 RETURNING id`, refundOrder).Scan(&id); err != nil {
			return err
		}
		return repo.AppendChainedLedgerTx(ctx, tx, &id, refundOrder, "CREDIT", refundAmount, "PAYMENT_SETTLEMENT", "")
	}); err != nil {
		t.Fatal(err)
	}
	sagatest.WaitStatus(t, env, "BOOKING", refundBook, "REQUIRES_REFUND")
	if rec := doAdminHTTP(t, r, "POST", "/api/v1/admin/refunds", payment.ProcessRefundRequest{OrderID: refundOrder, Reason: "Refund uji"}, admin); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	sagatest.WaitStatus(t, env, "BOOKING", refundBook, "REFUNDED")

	check := func(ctx context.Context) (bool, error) {
		var expected operationalMetrics
		err := env.PGPool.QueryRow(ctx, `SELECT
  (SELECT count(*) FROM home_care_bookings WHERE status IN ('CONFIRMED','IN_TRANSIT','IN_SERVICE')),
  (SELECT count(*) FROM consultations WHERE status IN ('PAID_WAITING_DOCTOR','ACTIVE')),
  (SELECT count(*) FROM ambulance_requests WHERE status IN ('SEARCHING_FLEET','FLEET_ASSIGNED','EN_ROUTE_PICKUP','ON_SCENE','EN_ROUTE_HOSPITAL')),
  (SELECT count(*) FROM healthcare_providers WHERE verification_status='PENDING'),
  (SELECT count(*) FROM home_care_bookings WHERE status='REQUIRES_REFUND')+(SELECT count(*) FROM consultations WHERE status='REQUIRES_REFUND')+(SELECT count(*) FROM ambulance_requests WHERE status='REQUIRES_REFUND'),
  (SELECT count(*) FROM ambulance_fleets WHERE is_active AND operational_status='AVAILABLE'),
  (SELECT count(*) FROM ambulance_fleets WHERE is_active AND operational_status IN ('ASSIGNED','DISPATCHED')),
  (SELECT COALESCE(sum(CASE WHEN entry_type='CREDIT' THEN amount ELSE -amount END),0) FROM financial_ledger_entries)`).Scan(&expected.ActiveBookings, &expected.ActiveConsultations, &expected.ActiveAmbulanceRequests, &expected.PendingProviderVerification, &expected.RequiresRefundCount, &expected.AvailableFleets, &expected.DispatchedFleets, &expected.LedgerBalance)
		if err != nil {
			return false, err
		}
		actual, err := readMetrics(t, r, admin)
		if err != nil {
			return false, err
		}
		if !actual.LedgerBalance.Equal(expected.LedgerBalance) {
			return false, nil
		}
		actual.LedgerBalance, expected.LedgerBalance = decimal.Zero, decimal.Zero
		return actual == expected, nil
	}
	testutil.WaitIdentity(t, check)
	papers := []struct {
		store         ordersaga.Store
		ref           uuid.UUID
		status, event string
	}{
		{ordersaga.Booking, book, "IN_TRANSIT", "IN_TRANSIT"}, {ordersaga.Consultation, cons, "ACTIVE", "ACTIVE"}, {ordersaga.Ambulance, ride.RequestID, "ON_SCENE", "ON_SCENE"}, {ordersaga.Booking, refundBook, "REFUNDED", "refunded"},
	}
	for _, p := range papers {
		sagatest.PublishFixture(t, env, p.store, p.ref)
	}
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		var drained bool
		err := env.PGPool.QueryRow(ctx, `SELECT NOT EXISTS(SELECT 1 FROM outbox WHERE published_at IS NULL)`).Scan(&drained)
		return drained, err
	})
	if _, err := env.PGPool.Exec(ctx, `INSERT INTO device_tokens (user_id,fcm_token) VALUES ($1,'fake-device')`, sagaPatient); err != nil {
		t.Fatal(err)
	}
	sender := &metricsSender{}
	workerCtx, cancelWorker := context.WithCancel(ctx)
	workerDone := make(chan struct{})
	go func() { defer close(workerDone); notification.New(env.PGPool, nil, sender).Jobs[0](workerCtx) }()
	defer func() { cancelWorker(); <-workerDone }()
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		var pending int
		err := env.PGPool.QueryRow(ctx, `SELECT count(*) FROM notification_deliveries WHERE status='PENDING'`).Scan(&pending)
		return pending == 0, err
	})
	cancelWorker()
	<-workerDone
	if sender.emails.Load() != 7 || sender.pushes.Load() != 7 {
		t.Errorf("expected seven distinct email and push events, got %d/%d", sender.emails.Load(), sender.pushes.Load())
	}
	for _, p := range papers {
		var status string
		var emails, pushes int
		if err := env.PGPool.QueryRow(ctx, `SELECT o.status,count(*) FILTER (WHERE d.channel='EMAIL' AND d.status='SENT' AND d.attempts=1),count(*) FILTER(WHERE d.channel='FCM' AND d.status='SENT' AND d.attempts=1) FROM reporting_orders o JOIN notification_deliveries d ON (o.order_type,o.order_ref)=(d.order_type,d.order_ref) WHERE o.order_ref=$1 AND d.event_name=$2 GROUP BY o.status`, p.ref, p.event).Scan(&status, &emails, &pushes); err != nil || status != p.status || emails != 1 || pushes != 1 {
			t.Errorf("order %s event %s: status=%s email=%d push=%d: %v", p.ref, p.event, status, emails, pushes, err)
		}
	}

	var versionBeforeRepublish int64
	if err := env.PGPool.QueryRow(ctx, `SELECT version FROM reporting_ledger WHERE singleton`).Scan(&versionBeforeRepublish); err != nil {
		t.Fatal(err)
	}

	if _, err := env.PGPool.Exec(ctx, `TRUNCATE reporting_orders,reporting_providers,reporting_fleets,reporting_ledger,notification_users,notification_orders,notification_deliveries CASCADE`); err != nil {
		t.Fatal(err)
	}
	if err := republish.Run(ctx, env.PGPool, ""); err != nil {
		t.Fatal(err)
	}
	testutil.WaitIdentity(t, check)
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		var rebuilt bool
		err := env.PGPool.QueryRow(ctx, `SELECT (SELECT count(*) FROM notification_orders)=4 AND (SELECT count(*) FROM notification_users)=(SELECT count(*) FROM users) AND NOT EXISTS (SELECT 1 FROM outbox WHERE published_at IS NULL)`).Scan(&rebuilt)
		return rebuilt, err
	})
	var ledgerBalance decimal.Decimal
	var projectedVersion, eventVersion int64
	if err := env.PGPool.QueryRow(ctx, `SELECT balance_after,version,(SELECT max(seq) FROM outbox WHERE source='payment' AND name='ledger_posted' AND aggregate_id='ledger') FROM reporting_ledger WHERE singleton`).Scan(&ledgerBalance, &projectedVersion, &eventVersion); err != nil || !ledgerBalance.Equal(retainedBalance) || projectedVersion <= versionBeforeRepublish || projectedVersion != eventVersion {
		t.Fatalf("republished ledger: balance=%s projected_version=%d event_version=%d: %v", ledgerBalance, projectedVersion, eventVersion, err)
	}

	var count int
	if err := env.PGPool.QueryRow(ctx, `SELECT count(*) FROM notification_deliveries`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("republish queued %d notifications: %v", count, err)
	}
}

func TestAuditSurvivesRelayRestartAndDeduplicatesEvent(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	ctx := t.Context()
	recorder := audit.NewAuditService(env.PGPool, "ambulance")
	id := uuid.NewString()
	if err := recorder.Record(ctx, audit.Entry{UserRole: "ANONYMOUS", Action: "AUDIT_B4_TEST", EntityType: "AMBULANCE_REQUEST", EntityID: id, Changes: map[string]any{"status": "COMPLETED", "full_name": "Nama Rahasia", "address": "Jl. Privat", "diagnosis": "data medis", "latitude": -6.1, "email": "secret@example.test", "phone_number": "0812345678"}}); err != nil {
		t.Fatal(err)
	}
	var e events.Event
	e.Source = "ambulance"
	e.Name = audit.Recorded
	if err := env.PGPool.QueryRow(ctx, `SELECT id,aggregate_id,payload,occurred_at,seq FROM outbox WHERE name='audit_recorded'`).Scan(&e.ID, &e.AggregateID, &e.Data, &e.OccurredAt, &e.Version); err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"Nama Rahasia", "Jl. Privat", "data medis", "latitude", "secret@example.test", "0812345678"} {
		if strings.Contains(string(e.Data), secret) {
			t.Errorf("audit event includes %q", secret)
		}
	}
	stop, err := sagatest.Start(ctx, env)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		var count int
		err := env.PGPool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE event_id=$1 AND created_at=$2 AND user_id IS NULL AND description LIKE '%'||$3||'%'`, e.ID, e.OccurredAt, id).Scan(&count)
		return count == 1, err
	})
	stop()
	if _, err := env.PGPool.Exec(ctx, `DELETE FROM inbox WHERE event_id=$1;`, e.ID); err != nil {
		t.Fatal(err)
	}
	processor := events.NewProcessor(env.PGPool)
	for _, sub := range reporting.New(env.PGPool, nil).Subscriptions {
		if sub.Consumer == "reporting_audit_ambulance" {
			if err := processor.Process(ctx, sub, e, 1); err != nil {
				t.Fatal(err)
			}
		}
	}
	var count int
	if err := env.PGPool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE event_id=$1`, e.ID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("duplicate audit rows: %d: %v", count, err)
	}
	if e.OccurredAt.IsZero() || time.Since(e.OccurredAt) > time.Hour {
		t.Fatal("invalid audit timestamp")
	}
}

type metricsSender struct{ emails, pushes atomic.Int32 }

func (*metricsSender) Configured(string) bool { return true }
func (s *metricsSender) SendEmail(context.Context, string, string, string) error {
	s.emails.Add(1)
	return nil
}
func (s *metricsSender) SendDevice(context.Context, string, string, string, map[string]string) error {
	s.pushes.Add(1)
	return nil
}

func TestBookingCreationAuditedInOrderTransaction(t *testing.T) {
	s := setupE2EOrders(t)
	book := booking.NewService(booking.NewRepository(s.env.PGPool), s.env.RedisClient, &stubE2ESnapGateway{})
	book.SetAuditLogger(audit.NewAuditService(s.env.PGPool, "booking"))
	start := tomorrowJakartaHour(12)
	res, err := book.CreateBooking(t.Context(), sagaPatient, &booking.CreateBookingRequest{HealthcareProviderID: sagaProvider, StartTime: start, EndTime: start.Add(time.Hour), ServiceAddress: "alamat privat"})
	if err != nil {
		t.Fatal(err)
	}
	var same bool
	if err := s.env.PGPool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM outbox o JOIN outbox a ON a.xmin=o.xmin WHERE o.aggregate_id=$1 AND o.name='order_changed' AND a.name='audit_recorded' AND a.payload->>'action'='BOOKING_CREATED' AND a.payload->>'entity_id'=$1)`, res.BookingID.String()).Scan(&same); err != nil || !same {
		t.Fatalf("booking audit not committed with order_changed: %v", err)
	}
}

type operationalMetrics struct {
	ActiveBookings              int             `json:"active_bookings"`
	ActiveConsultations         int             `json:"active_consultations"`
	ActiveAmbulanceRequests     int             `json:"active_ambulance_requests"`
	PendingProviderVerification int             `json:"pending_provider_verifications"`
	RequiresRefundCount         int             `json:"requires_refund_count"`
	AvailableFleets             int             `json:"available_fleets"`
	DispatchedFleets            int             `json:"dispatched_fleets"`
	LedgerBalance               decimal.Decimal `json:"ledger_balance"`
}

func readMetrics(t *testing.T, r http.Handler, bearer string) (operationalMetrics, error) {
	t.Helper()
	rec := doAdminHTTP(t, r, http.MethodGet, "/api/v1/admin/metrics", nil, bearer)
	if rec.Code != http.StatusOK {
		return operationalMetrics{}, fmt.Errorf("metrics HTTP %d: %s", rec.Code, rec.Body)
	}
	var result struct {
		Data operationalMetrics `json:"data"`
	}
	err := json.NewDecoder(rec.Body).Decode(&result)
	return result.Data, err
}
