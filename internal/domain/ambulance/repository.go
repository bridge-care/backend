package ambulance

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/platform/identitycopy"
	"github.com/bridge-care/backend/internal/platform/ordersaga"
)

var (
	ErrRequestNotFound     = errors.New("ambulance request not found")
	ErrNoFleetAvailable    = errors.New("no available ambulance fleet in service area")
	ErrFleetNotFound       = errors.New("ambulance fleet not found")
	ErrInvalidTransition   = errors.New("invalid ambulance request status transition")
	ErrActiveRequestExists = errors.New("patient already has an active ambulance request")
)

type Repository struct {
	pool *pgxpool.Pool
}

func NewRepository(pool *pgxpool.Pool) *Repository {
	return &Repository{pool: pool}
}

func (r *Repository) FindCoverageArea(ctx context.Context, lon, lat float64) (*CoverageArea, error) {
	query := `
		SELECT id, area_code, area_name, base_fare, per_km_fare
		FROM ambulance_coverage_areas
		WHERE is_active = TRUE
		  AND ST_Contains(boundary, ST_SetSRID(ST_MakePoint($1, $2), 4326))
		LIMIT 1
	`
	var area CoverageArea
	err := r.pool.QueryRow(ctx, query, lon, lat).Scan(
		&area.ID, &area.AreaCode, &area.AreaName, &area.BaseFare, &area.PerKMFare,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrOutOfServiceArea
		}
		return nil, fmt.Errorf("check coverage area error: %w", err)
	}
	return &area, nil
}

func (r *Repository) DispatchAndCreateRequestTx(ctx context.Context, req *Request) (*AssignedFleetDetails, error) {
	const identityQuery = `SELECT 1 FROM ambulance_users WHERE id=$1`
	if err := identitycopy.WaitForMatch(ctx, r.pool, identityQuery, req.PatientID); err != nil {
		return nil, err
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin dispatch tx error: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := identitycopy.RequireRow(ctx, tx, identityQuery+` FOR KEY SHARE`, req.PatientID); err != nil {
		return nil, err
	}

	var hasActive bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM ambulance_requests
			WHERE patient_id = $1
			  AND status IN ('SEARCHING_FLEET', 'FLEET_ASSIGNED', 'EN_ROUTE_PICKUP', 'ON_SCENE', 'EN_ROUTE_HOSPITAL')
		)
	`, req.PatientID).Scan(&hasActive); err != nil {
		return nil, fmt.Errorf("check active ambulance request error: %w", err)
	}
	if hasActive {
		return nil, ErrActiveRequestExists
	}

	fleet, details, distKM, err := lockNearestFleetTx(ctx, tx, req.PickupLongitude, req.PickupLatitude)
	if err != nil && !errors.Is(err, ErrNoFleetAvailable) {
		return nil, err
	}

	if errors.Is(err, ErrNoFleetAvailable) || fleet == nil {
		req.Status = "NO_FLEET_AVAILABLE"
		req.AssignedFleetID = nil
	} else {
		req.AssignedFleetID = &fleet.ID
		req.Status = "FLEET_ASSIGNED"
		roundedDist := math.Round(distKM*100) / 100
		req.EstimatedDistanceKM = &roundedDist
	}

	if err := insertRequestTx(ctx, tx, req); err != nil {
		return nil, err
	}
	if err := ordersaga.Ambulance.AppendAudited(ctx, tx, req.ID, audit.Entry{UserID: &req.PatientID, UserRole: "PATIENT", Action: "AMBULANCE_DISPATCHED", EntityType: "AMBULANCE_REQUEST", EntityID: req.ID.String(), Changes: map[string]any{"status": req.Status}}); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit dispatch tx error: %w", err)
	}
	return details, nil
}

func lockNearestFleetTx(ctx context.Context, tx pgx.Tx, lon, lat float64) (*Fleet, *AssignedFleetDetails, float64, error) {
	query := `
		SELECT f.id, f.vehicle_plate_number, f.model_name, f.driver_id, f.operational_status::text,
		       f.latitude, f.longitude, u.full_name, u.phone_number,
		       COALESCE(ST_DistanceSphere(f.current_location, ST_SetSRID(ST_MakePoint($1, $2), 4326)) / 1000.0, 999999.0)
		FROM ambulance_fleets f
		JOIN ambulance_users u ON u.id = f.driver_id
		WHERE f.operational_status = 'AVAILABLE'
		  AND f.is_active = TRUE
		ORDER BY COALESCE(ST_DistanceSphere(f.current_location, ST_SetSRID(ST_MakePoint($1, $2), 4326)), 999999999.0) ASC
		LIMIT 1
		FOR UPDATE OF f SKIP LOCKED
	`
	var f Fleet
	var driverName, driverPhone string
	var distKM float64
	err := tx.QueryRow(ctx, query, lon, lat).Scan(
		&f.ID, &f.VehiclePlateNumber, &f.ModelName, &f.DriverID, &f.OperationalStatus,
		&f.Latitude, &f.Longitude, &driverName, &driverPhone, &distKM,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, 0, ErrNoFleetAvailable
		}
		return nil, nil, 0, fmt.Errorf("lock nearest fleet error: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		UPDATE ambulance_fleets
		SET operational_status = 'ASSIGNED', updated_at = CURRENT_TIMESTAMP
		WHERE id = $1
	`, f.ID); err != nil {
		return nil, nil, 0, fmt.Errorf("assign fleet status error: %w", err)
	}

	fLat, fLon := 0.0, 0.0
	if f.Latitude != nil {
		fLat = *f.Latitude
	}
	if f.Longitude != nil {
		fLon = *f.Longitude
	}
	if fLat != 0 || fLon != 0 {
		distKM = HaversineKM(fLat, fLon, lat, lon)
	}
	details := &AssignedFleetDetails{
		FleetID:                 f.ID,
		VehiclePlateNumber:      f.VehiclePlateNumber,
		DriverName:              driverName,
		DriverPhone:             driverPhone,
		CurrentLatitude:         fLat,
		CurrentLongitude:        fLon,
		EstimatedArrivalMinutes: EstimateETAMinutes(distKM),
	}
	return &f, details, distKM, nil
}

func insertRequestTx(ctx context.Context, tx pgx.Tx, req *Request) error {
	query := `
		INSERT INTO ambulance_requests (
			id, request_code, patient_id, assigned_fleet_id,
			pickup_address, pickup_latitude, pickup_longitude, pickup_geom,
			destination_hospital_name, destination_latitude, destination_longitude, destination_geom,
			status, estimated_distance_km, total_fare, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4,
			$5, $6::double precision, $7::double precision, ST_SetSRID(ST_MakePoint($7::double precision, $6::double precision), 4326),
			$8, $9::double precision, $10::double precision,
			CASE WHEN $9::double precision IS NOT NULL AND $10::double precision IS NOT NULL THEN ST_SetSRID(ST_MakePoint($10::double precision, $9::double precision), 4326) ELSE NULL END,
			$11::ambulance_request_status_enum, $12, $13, $14, $15
		)
	`
	_, err := tx.Exec(ctx, query,
		req.ID, req.RequestCode, req.PatientID, req.AssignedFleetID,
		req.PickupAddress, req.PickupLatitude, req.PickupLongitude,
		req.DestinationHospitalName, req.DestinationLatitude, req.DestinationLongitude,
		req.Status, req.EstimatedDistanceKM, req.TotalFare, req.CreatedAt, req.UpdatedAt,
	)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "uq_ambulance_active_patient" {
			return ErrActiveRequestExists
		}
		return fmt.Errorf("create ambulance request error: %w", err)
	}
	return nil
}

func (r *Repository) GetLatestTelemetryPoint(ctx context.Context, fleetID uuid.UUID) (*TelemetryPoint, error) {
	var pt TelemetryPoint
	err := r.pool.QueryRow(ctx, `
		SELECT latitude, longitude, recorded_at
		FROM ambulance_telemetry_locations
		WHERE fleet_id = $1
		ORDER BY recorded_at DESC
		LIMIT 1
	`, fleetID).Scan(&pt.Latitude, &pt.Longitude, &pt.RecordedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("get latest telemetry error: %w", err)
	}
	return &pt, nil
}

func (r *Repository) InsertTelemetryOnly(ctx context.Context, fleetID uuid.UUID, lat, lon float64) (time.Time, error) {
	now := time.Now().UTC()
	_, err := r.pool.Exec(ctx, `
		INSERT INTO ambulance_telemetry_locations (id, fleet_id, location, latitude, longitude, recorded_at)
		VALUES ($1, $2, ST_SetSRID(ST_MakePoint($4::double precision, $3::double precision), 4326), $3::double precision, $4::double precision, $5)
	`, uuid.New(), fleetID, lat, lon, now)
	if err != nil {
		return time.Time{}, fmt.Errorf("insert telemetry error: %w", err)
	}
	return now, nil
}

func (r *Repository) GetFleetByDriverID(ctx context.Context, driverID uuid.UUID) (*Fleet, error) {
	query := `
		SELECT id, vehicle_plate_number, model_name, driver_id, operational_status::text,
		       is_active, latitude, longitude, last_location_updated_at, created_at, updated_at
		FROM ambulance_fleets
		WHERE driver_id = $1 AND is_active = TRUE
	`
	var f Fleet
	err := r.pool.QueryRow(ctx, query, driverID).Scan(
		&f.ID, &f.VehiclePlateNumber, &f.ModelName, &f.DriverID, &f.OperationalStatus,
		&f.IsActive, &f.Latitude, &f.Longitude, &f.LastLocationUpdatedAt, &f.CreatedAt, &f.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrFleetNotFound
		}
		return nil, fmt.Errorf("get fleet by driver error: %w", err)
	}
	return &f, nil
}

func (r *Repository) GetActiveRequestByFleetID(ctx context.Context, fleetID uuid.UUID) (*Request, error) {
	query := `
		SELECT id, request_code, patient_id, assigned_fleet_id,
		       pickup_address, pickup_latitude, pickup_longitude,
		       destination_hospital_name, destination_latitude, destination_longitude,
		       status::text, estimated_distance_km, total_fare, created_at, updated_at
		FROM ambulance_requests
		WHERE assigned_fleet_id = $1
		  AND status IN ('FLEET_ASSIGNED', 'EN_ROUTE_PICKUP', 'ON_SCENE', 'EN_ROUTE_HOSPITAL')
		ORDER BY created_at DESC
		LIMIT 1
	`
	var req Request
	err := r.pool.QueryRow(ctx, query, fleetID).Scan(
		&req.ID, &req.RequestCode, &req.PatientID, &req.AssignedFleetID,
		&req.PickupAddress, &req.PickupLatitude, &req.PickupLongitude,
		&req.DestinationHospitalName, &req.DestinationLatitude, &req.DestinationLongitude,
		&req.Status, &req.EstimatedDistanceKM, &req.TotalFare, &req.CreatedAt, &req.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("get active request by fleet error: %w", err)
	}
	return &req, nil
}

func (r *Repository) readCustomerContact(ctx context.Context, userID uuid.UUID) (*CustomerContact, error) {
	var c CustomerContact
	err := identitycopy.WaitForRow(ctx, r.pool, `SELECT full_name, email, phone_number FROM ambulance_users WHERE id = $1`, []any{userID}, &c.FullName, &c.Email, &c.Phone)
	if err != nil {
		return nil, fmt.Errorf("get customer contact error: %w", err)
	}
	return &c, nil
}

func (r *Repository) ListFleets(ctx context.Context) ([]FleetStatusItem, error) {
	query := `
		SELECT f.id, f.vehicle_plate_number, f.model_name, f.driver_id, u.full_name,
		       f.operational_status::text, f.is_active,
		       COALESCE(lt.latitude, f.latitude),
		       COALESCE(lt.longitude, f.longitude),
		       COALESCE(lt.recorded_at, f.last_location_updated_at)
		FROM ambulance_fleets f
		JOIN ambulance_users u ON u.id = f.driver_id
		LEFT JOIN LATERAL (
			SELECT latitude, longitude, recorded_at
			FROM ambulance_telemetry_locations t
			WHERE t.fleet_id = f.id
			ORDER BY recorded_at DESC
			LIMIT 1
		) lt ON TRUE
		WHERE f.is_active = TRUE
		ORDER BY f.vehicle_plate_number ASC
	`
	rows, err := r.pool.Query(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("list fleets error: %w", err)
	}
	defer rows.Close()

	items := make([]FleetStatusItem, 0)
	for rows.Next() {
		var it FleetStatusItem
		if scanErr := rows.Scan(
			&it.ID, &it.VehiclePlateNumber, &it.ModelName, &it.DriverID, &it.DriverName,
			&it.OperationalStatus, &it.IsActive, &it.Latitude, &it.Longitude, &it.LastLocationUpdatedAt,
		); scanErr != nil {
			return nil, scanErr
		}
		items = append(items, it)
	}
	return items, rows.Err()
}

func (r *Repository) ListRequests(ctx context.Context, f RequestListFilter) ([]Request, int, error) {
	var total int
	err := r.pool.QueryRow(ctx, `
		SELECT COUNT(*)
		FROM ambulance_requests ar
		LEFT JOIN ambulance_fleets fl ON fl.id = ar.assigned_fleet_id
		WHERE ($1::uuid IS NULL OR ar.patient_id = $1)
		  AND ($2::uuid IS NULL OR fl.driver_id = $2)
		  AND ($3 = '' OR ar.status::text = $3)
	`, f.PatientID, f.DriverID, f.Status).Scan(&total)
	if err != nil {
		return nil, 0, fmt.Errorf("count ambulance requests error: %w", err)
	}

	rows, err := r.pool.Query(ctx, `
		SELECT ar.id, ar.request_code, ar.patient_id, ar.assigned_fleet_id,
		       ar.pickup_address, ar.pickup_latitude, ar.pickup_longitude,
		       ar.destination_hospital_name, ar.destination_latitude, ar.destination_longitude,
		       ar.status::text, ar.estimated_distance_km, ar.total_fare, ar.created_at, ar.updated_at
		FROM ambulance_requests ar
		LEFT JOIN ambulance_fleets fl ON fl.id = ar.assigned_fleet_id
		WHERE ($1::uuid IS NULL OR ar.patient_id = $1)
		  AND ($2::uuid IS NULL OR fl.driver_id = $2)
		  AND ($3 = '' OR ar.status::text = $3)
		ORDER BY ar.created_at DESC
		LIMIT $4 OFFSET $5
	`, f.PatientID, f.DriverID, f.Status, f.Limit, (f.Page-1)*f.Limit)
	if err != nil {
		return nil, 0, fmt.Errorf("list ambulance requests error: %w", err)
	}
	defer rows.Close()

	list := make([]Request, 0)
	for rows.Next() {
		var req Request
		if scanErr := rows.Scan(
			&req.ID, &req.RequestCode, &req.PatientID, &req.AssignedFleetID,
			&req.PickupAddress, &req.PickupLatitude, &req.PickupLongitude,
			&req.DestinationHospitalName, &req.DestinationLatitude, &req.DestinationLongitude,
			&req.Status, &req.EstimatedDistanceKM, &req.TotalFare, &req.CreatedAt, &req.UpdatedAt,
		); scanErr != nil {
			return nil, 0, scanErr
		}
		list = append(list, req)
	}
	return list, total, rows.Err()
}

func (r *Repository) GetRequestByID(ctx context.Context, id uuid.UUID) (*Request, *AssignedFleetDetails, *uuid.UUID, error) {
	query := `
		SELECT ar.id, ar.request_code, ar.patient_id, ar.assigned_fleet_id,
		       ar.pickup_address, ar.pickup_latitude, ar.pickup_longitude,
		       ar.destination_hospital_name, ar.destination_latitude, ar.destination_longitude,
		       ar.status::text, ar.estimated_distance_km, ar.total_fare, ar.created_at, ar.updated_at,
		       f.vehicle_plate_number, f.driver_id, u.full_name, u.phone_number,
		       COALESCE(lt.latitude, f.latitude), COALESCE(lt.longitude, f.longitude)
		FROM ambulance_requests ar
		LEFT JOIN ambulance_fleets f ON f.id = ar.assigned_fleet_id
		LEFT JOIN ambulance_users u ON u.id = f.driver_id
		LEFT JOIN LATERAL (
			SELECT latitude, longitude
			FROM ambulance_telemetry_locations t
			WHERE t.fleet_id = f.id
			ORDER BY recorded_at DESC
			LIMIT 1
		) lt ON TRUE
		WHERE ar.id = $1
	`
	var req Request
	var plate, driverName, driverPhone *string
	var driverID *uuid.UUID
	var lat, lon *float64
	err := r.pool.QueryRow(ctx, query, id).Scan(
		&req.ID, &req.RequestCode, &req.PatientID, &req.AssignedFleetID,
		&req.PickupAddress, &req.PickupLatitude, &req.PickupLongitude,
		&req.DestinationHospitalName, &req.DestinationLatitude, &req.DestinationLongitude,
		&req.Status, &req.EstimatedDistanceKM, &req.TotalFare, &req.CreatedAt, &req.UpdatedAt,
		&plate, &driverID, &driverName, &driverPhone, &lat, &lon,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, nil, ErrRequestNotFound
		}
		return nil, nil, nil, fmt.Errorf("get ambulance request error: %w", err)
	}

	details := buildAssignedFleetDetails(&req, plate, driverName, driverPhone, lat, lon)
	return &req, details, driverID, nil
}

func buildAssignedFleetDetails(req *Request, plate, driverName, driverPhone *string, lat, lon *float64) *AssignedFleetDetails {
	if req.AssignedFleetID == nil || plate == nil {
		return nil
	}
	fLat, fLon := 0.0, 0.0
	if lat != nil {
		fLat = *lat
	}
	if lon != nil {
		fLon = *lon
	}
	dName, dPhone := "", ""
	if driverName != nil {
		dName = *driverName
	}
	if driverPhone != nil {
		dPhone = *driverPhone
	}
	distKM := HaversineKM(fLat, fLon, req.PickupLatitude, req.PickupLongitude)
	if req.Status == "EN_ROUTE_HOSPITAL" && req.DestinationLatitude != nil && req.DestinationLongitude != nil {
		distKM = HaversineKM(fLat, fLon, *req.DestinationLatitude, *req.DestinationLongitude)
	}
	return &AssignedFleetDetails{
		FleetID:                 *req.AssignedFleetID,
		VehiclePlateNumber:      *plate,
		DriverName:              dName,
		DriverPhone:             dPhone,
		CurrentLatitude:         fLat,
		CurrentLongitude:        fLon,
		EstimatedArrivalMinutes: EstimateETAMinutes(distKM),
	}
}
