package e2e_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/services/ambulance"
)

func TestAmbulanceServiceTelemetryCrossesReplicas(t *testing.T) {
	f := setupAmbulanceService(t)
	order := createServiceAmbulance(t, f)
	if order.AssignedFleet == nil || order.AssignedFleet.VehiclePlateNumber != "B 1122 EM" {
		t.Fatalf("closest PostGIS fleet not assigned: %+v", order.AssignedFleet)
	}
	var snapshots int
	if err := f.owner.PGPool.QueryRow(t.Context(), `SELECT count(*) FROM outbox WHERE source='ambulance' AND name='fleet_changed' AND aggregate_id=$1`, order.AssignedFleet.FleetID.String()).Scan(&snapshots); err != nil || snapshots != 2 {
		t.Fatalf("expected fleet snapshots on insert and dispatch, got %d: %v", snapshots, err)
	}
	replicaURL := f.startReplica()
	ticket := func() string {
		return decodeResponseData[ambulance.AmbulanceWSTicketResponse](t, expectResponse(t, http.MethodPost, f.apiURL+"/api/v1/ambulance/ws-ticket", f.patient, "",
			ambulance.AmbulanceWSTicketRequest{RequestID: &order.RequestID}, http.StatusOK)).Ticket
	}
	wsURL := "ws" + strings.TrimPrefix(replicaURL, "http") + "/ws/ambulance?ticket="
	conn, res, err := websocket.DefaultDialer.DialContext(t.Context(), wsURL+ticket(), http.Header{"Origin": {"https://other.test"}})
	if conn != nil {
		_ = conn.Close()
	}
	if res != nil {
		defer func() { _ = res.Body.Close() }()
	}
	if err == nil || res == nil || res.StatusCode != http.StatusForbidden {
		t.Fatalf("unexpected origin response: %v (%v)", res, err)
	}
	conn, _, err = websocket.DefaultDialer.DialContext(t.Context(), wsURL+ticket(), http.Header{"Origin": {fixtureOrigin}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	channel := "ambulance:channel:request:" + order.RequestID.String()
	testutil.WaitIdentity(t, func(ctx context.Context) (bool, error) {
		count, err := f.cache.RedisClient.PubSubNumSub(ctx, channel).Result()
		return count[channel] == 1, err
	})
	location := ambulance.DriverLocationRequest{Latitude: -6.192, Longitude: 106.842}
	expectResponse(t, http.MethodPost, f.apiURL+"/api/v1/ambulance/driver/location", f.driver, "", location, http.StatusOK)
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var message struct {
		Event string                      `json:"event"`
		Data  ambulance.LocationBroadcast `json:"data"`
	}
	if err := conn.ReadJSON(&message); err != nil {
		t.Fatal(err)
	}
	if message.Event != "LOCATION_UPDATED" || message.Data.RequestID == nil || *message.Data.RequestID != order.RequestID || message.Data.FleetID != order.AssignedFleet.FleetID || message.Data.Latitude != location.Latitude || message.Data.Longitude != location.Longitude {
		t.Fatalf("unexpected telemetry event: %+v", message)
	}
	var saved bool
	if err := f.owner.PGPool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM ambulance_telemetry_locations WHERE fleet_id=$1 AND ST_SRID(location)=4326)`, message.Data.FleetID).Scan(&saved); err != nil || !saved {
		t.Fatalf("telemetry was not saved to the service database: %v", err)
	}
}
