package e2e

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/platform/events"
	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/platform/servicehost"
	"github.com/bridge-care/backend/internal/platform/sessionstate"
	"github.com/bridge-care/backend/internal/platform/token"
	"github.com/bridge-care/backend/internal/platform/token/tokentest"
	"github.com/bridge-care/backend/internal/republish"
	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/services/identity/auth"
	"github.com/bridge-care/backend/services/notification"
	"github.com/bridge-care/backend/services/reporting"
)

func TestRepublishToStandaloneServices(t *testing.T) {
	mono := testutil.SetupIsolatedTestEnv(t)
	reportDB := openServiceDatabase(t, mono, "reporting", reporting.Migrations())
	notificationDB := openServiceDatabase(t, mono, "notification", notification.Migrations())
	nats := testutil.StartNATS(t)
	ctx := t.Context()
	if err := database.SeedAll(ctx, mono.PGPool); err != nil {
		t.Fatal(err)
	}
	patient := uuid.MustParse("60000000-0000-0000-0000-000000000006")
	order := uuid.New()
	if _, err := mono.PGPool.Exec(ctx, `INSERT INTO home_care_bookings (id,booking_code,patient_id,healthcare_provider_id,booking_period,service_address,service_latitude,service_longitude,base_price,total_price,status)
 VALUES ($1,'REPLAY-ORDER',$2,'31000000-0000-0000-0000-000000000003',tstzrange(now(),now()+interval '1 hour','[)'),'Jakarta',-6.2,106.8,100000,100000,'CONFIRMED')`, order, patient); err != nil {
		t.Fatal(err)
	}
	if err := republish.Run(ctx, mono.PGPool, ""); err != nil {
		t.Fatal(err)
	}

	signer, verifier := tokentest.New(t)
	bearer := tokentest.Access(t, signer, token.Claims{UserID: uuid.NewString(), Role: "ADMIN"})
	reports := reporting.New(reportDB, middleware.Authenticate(verifier))
	sink := &replaySender{}
	deliveries := notification.New(notificationDB, nil, sink)
	for _, start := range []func() (func(), error){
		func() (func(), error) { return events.Start(ctx, reportDB, nats.URL, reports.Subscriptions...) },
		func() (func(), error) {
			return events.Start(ctx, notificationDB, nats.URL, deliveries.Subscriptions...)
		},
		func() (func(), error) { return events.Start(ctx, mono.PGPool, nats.URL) },
	} {
		stop, err := start()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(stop)
	}
	workerCtx, cancel := context.WithCancel(ctx)
	workerDone := make(chan struct{})
	go func() { defer close(workerDone); deliveries.Jobs[0](workerCtx) }()
	t.Cleanup(func() { cancel(); <-workerDone })
	router := servicehost.Router(reports, false, nil)
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		rec := requestMetrics(router, bearer)
		var res struct {
			Data struct {
				ActiveBookings int `json:"active_bookings"`
			}
		}
		if rec.Code != http.StatusOK {
			return false, nil
		}
		err := json.NewDecoder(rec.Body).Decode(&res)
		return res.Data.ActiveBookings == 1, err
	})
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		var ready bool
		err := notificationDB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM notification_orders o JOIN notification_users u ON u.id=o.patient_id
   WHERE o.order_ref=$1 AND o.order_code='REPLAY-ORDER' AND o.patient_id=$2 AND u.email='sarah.santoso@bridgecare.id' AND u.is_active)`, order, patient).Scan(&ready)
		return ready, err
	})
	var deliveriesQueued int
	if err := notificationDB.QueryRow(ctx, `SELECT count(*) FROM notification_deliveries`).Scan(&deliveriesQueued); err != nil || deliveriesQueued != 0 || sink.calls.Load() != 0 {
		t.Fatalf("republish queued %d deliveries, called sender %d times: %v", deliveriesQueued, sink.calls.Load(), err)
	}
}

type replaySender struct{ calls atomic.Int32 }

func (*replaySender) Configured(string) bool { return true }
func (s *replaySender) SendEmail(context.Context, string, string, string) error {
	s.calls.Add(1)
	return nil
}
func (s *replaySender) SendDevice(context.Context, string, string, string, map[string]string) error {
	s.calls.Add(1)
	return nil
}

func TestStandaloneReportingJWKSAndRedisAccess(t *testing.T) {
	mono := testutil.SetupIsolatedTestEnv(t)
	db := openServiceDatabase(t, mono, "reporting", reporting.Migrations())
	signer, _ := tokentest.New(t)
	jwksHandler := token.NewJWKSHandler(signer.PublicKey())
	var ready atomic.Bool
	jwks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !ready.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		jwksHandler(w, r)
	}))
	t.Cleanup(jwks.Close)
	id := uuid.NewString()
	bearer := tokentest.Access(t, signer, token.Claims{UserID: id, Role: "ADMIN"})
	ctx := t.Context()
	checker := sessionstate.New(mono.RedisClient)
	module := reporting.New(db, middleware.Authenticate(token.NewJWKSVerifier(jwks.URL+token.JWKSPath), checker))
	router := servicehost.Router(module, false, nil)
	assertMetricStatus(t, router, bearer, http.StatusUnauthorized)
	ready.Store(true)
	testutil.WaitIdentity(t, func(context.Context) (bool, error) { return requestMetrics(router, bearer).Code == http.StatusOK, nil })
	patient := tokentest.Access(t, signer, token.Claims{UserID: uuid.NewString(), Role: "PATIENT"})
	assertMetricStatus(t, router, patient, http.StatusForbidden)

	identity := auth.NewService(auth.NewRepository(mono.PGPool), &config.Config{}, mono.RedisClient, signer)
	if err := identity.RevokeUserTokensBefore(ctx, id, time.Hour); err != nil {
		t.Fatal(err)
	}
	assertMetricStatus(t, router, bearer, http.StatusUnauthorized)
	inactiveID := uuid.NewString()
	inactive := tokentest.Access(t, signer, token.Claims{UserID: inactiveID, Role: "ADMIN"})
	if err := mono.RedisClient.Set(ctx, sessionstate.InactiveUserPrefix+inactiveID, "1", 0).Err(); err != nil {
		t.Fatal(err)
	}
	assertMetricStatus(t, router, inactive, http.StatusUnauthorized)
	claims, err := token.NewLocalVerifier(signer.PublicKey()).Verify(ctx, patient, token.Access)
	if err != nil {
		t.Fatal(err)
	}
	if err := mono.RedisClient.Set(ctx, sessionstate.RevokedJTIPrefix+claims.ID, "1", time.Hour).Err(); err != nil {
		t.Fatal(err)
	}
	assertMetricStatus(t, router, patient, http.StatusUnauthorized)

	if err := mono.RedisClient.Close(); err != nil {
		t.Fatal(err)
	}
	assertMetricStatus(t, router, tokentest.Access(t, signer, token.Claims{UserID: uuid.NewString(), Role: "ADMIN"}), http.StatusUnauthorized)
}

func requestMetrics(router http.Handler, bearer string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/metrics", nil)
	req.Header.Set("Authorization", "Bearer "+bearer)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func assertMetricStatus(t *testing.T, router http.Handler, bearer string, want int) {
	t.Helper()
	if rec := requestMetrics(router, bearer); rec.Code != want {
		t.Fatalf("metrics status=%d, want=%d: %s", rec.Code, want, rec.Body)
	}
}

func openServiceDatabase(t *testing.T, env *testutil.TestEnv, name string, source fs.FS) *pgxpool.Pool {
	t.Helper()
	pool, _ := testutil.CreateDatabase(t, env, name)
	if err := database.RunServiceMigrations(t.Context(), pool, source); err != nil {
		t.Fatal(err)
	}
	return pool
}
