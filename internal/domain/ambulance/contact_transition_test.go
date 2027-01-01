package ambulance_test

import (
	"fmt"
	"testing"

	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/domain/ambulance"
	"github.com/bridge-care/backend/internal/platform/authz"
	"github.com/bridge-care/backend/internal/platform/config"
	"github.com/bridge-care/backend/internal/testutil"
)

func TestArrivalWithoutContactRemainsBillable(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	id := insertArrivalRequest(t, env, 0)
	repo := ambulance.NewRepository(env.PGPool)
	svc := ambulance.NewService(repo, env.RedisClient, &stubAmbulanceSnap{}, nil, &config.Config{})
	res, err := svc.UpdateStatus(t.Context(), authz.Subject{UserID: uuid.New(), Role: "DISPATCHER"}, id, "ARRIVED_HOSPITAL")
	if err != nil || res.CurrentStatus != "ARRIVED_HOSPITAL" || res.PaymentDetails != nil {
		t.Fatalf("expected hospital arrival with deferred invoice, got %+v: %v", res, err)
	}
	var state string
	if err := env.PGPool.QueryRow(t.Context(), `SELECT billing_status FROM ambulance_requests WHERE id = $1`, id).Scan(&state); err != nil || state != "PENDING" {
		t.Fatalf("expected durable billing intent, got %q: %v", state, err)
	}
}

func insertArrivalRequest(t *testing.T, env *testutil.TestEnv, n int) uuid.UUID {
	t.Helper()
	patient, id := uuid.New(), uuid.New()
	if _, err := env.PGPool.Exec(t.Context(), `
		INSERT INTO users (id, email, password_hash, full_name, phone_number, role)
		VALUES ($1, $2, 'xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx', 'Patient', $3, 'PATIENT')
	`, patient, fmt.Sprintf("arrival-%d@example.net", n), fmt.Sprintf("081100000%02d", n)); err != nil {
		t.Fatal(err)
	}
	if _, err := env.PGPool.Exec(t.Context(), `
		INSERT INTO ambulance_requests (id, request_code, patient_id, pickup_address, pickup_latitude, pickup_longitude, status)
		VALUES ($1, $3, $2, 'Jakarta', -6.19, 106.84, 'EN_ROUTE_HOSPITAL')
	`, id, patient, fmt.Sprintf("arrival-%d", n)); err != nil {
		t.Fatal(err)
	}
	return id
}
