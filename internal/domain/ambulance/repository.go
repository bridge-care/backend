package ambulance

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrRequestNotFound  = errors.New("ambulance request not found")
	ErrNoFleetAvailable = errors.New("no available ambulance fleet in service area")
	ErrFleetNotFound    = errors.New("ambulance fleet not found")
)

type Repository interface {
	FindAndLockNearestFleet(ctx context.Context, lon float64, lat float64) (*Fleet, string, string, error)
	CreateRequest(ctx context.Context, req *Request) error
	GetRequestByID(ctx context.Context, id uuid.UUID) (*Request, *AssignedFleetDetails, error)
	UpdateRequestStatus(ctx context.Context, id uuid.UUID, status string) error
	InsertTelemetry(ctx context.Context, fleetID uuid.UUID, lat float64, lon float64) error
	GetFleetByDriverID(ctx context.Context, driverID uuid.UUID) (*Fleet, error)
}

type postgresRepository struct {
	pool *pgxpool.Pool
}

func NewRepository(pool *pgxpool.Pool) Repository {
	return &postgresRepository{pool: pool}
}

func (r *postgresRepository) FindAndLockNearestFleet(ctx context.Context, lon float64, lat float64) (*Fleet, string, string, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, "", "", fmt.Errorf("begin tx error: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	query := `
		SELECT f.id, f.vehicle_plate_number, f.model_name, f.driver_id, f.operational_status,
		       f.latitude, f.longitude, u.full_name, u.phone_number
		FROM ambulance_fleets f
		JOIN users u ON u.id = f.driver_id
		WHERE f.operational_status = 'AVAILABLE' AND f.is_active = true
		ORDER BY ST_Distance(f.current_location, ST_SetSRID(ST_MakePoint($1, $2), 4326)) ASC
		LIMIT 1
		FOR UPDATE SKIP LOCKED
	`

	row := tx.QueryRow(ctx, query, lon, lat)
	var f Fleet
	var driverName, driverPhone string
	err = row.Scan(
		&f.ID,
		&f.VehiclePlateNumber,
		&f.ModelName,
		&f.DriverID,
		&f.OperationalStatus,
		&f.Latitude,
		&f.Longitude,
		&driverName,
		&driverPhone,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, "", "", ErrNoFleetAvailable
		}
		return nil, "", "", fmt.Errorf("lock fleet error: %w", err)
	}

	updateQuery := `
		UPDATE ambulance_fleets
		SET operational_status = 'ASSIGNED', updated_at = CURRENT_TIMESTAMP
		WHERE id = $1
	`
	if _, err := tx.Exec(ctx, updateQuery, f.ID); err != nil {
		return nil, "", "", fmt.Errorf("update fleet status error: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, "", "", fmt.Errorf("commit tx error: %w", err)
	}

	return &f, driverName, driverPhone, nil
}

func (r *postgresRepository) CreateRequest(ctx context.Context, req *Request) error {
	query := `
		INSERT INTO ambulance_requests (
			id, request_code, patient_id, assigned_fleet_id,
			pickup_address, pickup_latitude, pickup_longitude, pickup_geom,
			destination_hospital_name, destination_latitude, destination_longitude, destination_geom,
			status, estimated_distance_km, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4,
			$5, $6, $7, ST_SetSRID(ST_MakePoint($7, $6), 4326),
			$8, $9, $10,
			CASE WHEN $9 IS NOT NULL AND $10 IS NOT NULL THEN ST_SetSRID(ST_MakePoint($10, $9), 4326) ELSE NULL END,
			$11, $12, $13, $14
		)
	`
	_, err := r.pool.Exec(ctx, query,
		req.ID,
		req.RequestCode,
		req.PatientID,
		req.AssignedFleetID,
		req.PickupAddress,
		req.PickupLatitude,
		req.PickupLongitude,
		req.DestinationHospitalName,
		req.DestinationLatitude,
		req.DestinationLongitude,
		req.Status,
		req.EstimatedDistanceKM,
		req.CreatedAt,
		req.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("create ambulance request error: %w", err)
	}
	return nil
}

func (r *postgresRepository) GetRequestByID(ctx context.Context, id uuid.UUID) (*Request, *AssignedFleetDetails, error) {
	query := `
		SELECT ar.id, ar.request_code, ar.patient_id, ar.assigned_fleet_id,
		       ar.pickup_address, ar.pickup_latitude, ar.pickup_longitude,
		       ar.destination_hospital_name, ar.destination_latitude, ar.destination_longitude,
		       ar.status, ar.estimated_distance_km, ar.created_at, ar.updated_at,
		       f.vehicle_plate_number, u.full_name, u.phone_number, f.latitude, f.longitude
		FROM ambulance_requests ar
		LEFT JOIN ambulance_fleets f ON f.id = ar.assigned_fleet_id
		LEFT JOIN users u ON u.id = f.driver_id
		WHERE ar.id = $1
	`
	row := r.pool.QueryRow(ctx, query, id)
	var req Request
	var plate, driverName, driverPhone *string
	var lat, lon *float64

	err := row.Scan(
		&req.ID,
		&req.RequestCode,
		&req.PatientID,
		&req.AssignedFleetID,
		&req.PickupAddress,
		&req.PickupLatitude,
		&req.PickupLongitude,
		&req.DestinationHospitalName,
		&req.DestinationLatitude,
		&req.DestinationLongitude,
		&req.Status,
		&req.EstimatedDistanceKM,
		&req.CreatedAt,
		&req.UpdatedAt,
		&plate,
		&driverName,
		&driverPhone,
		&lat,
		&lon,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, ErrRequestNotFound
		}
		return nil, nil, fmt.Errorf("get ambulance request error: %w", err)
	}

	var fleetDetails *AssignedFleetDetails
	if req.AssignedFleetID != nil && plate != nil {
		fLat := 0.0
		fLon := 0.0
		if lat != nil {
			fLat = *lat
		}
		if lon != nil {
			fLon = *lon
		}
		dName := ""
		if driverName != nil {
			dName = *driverName
		}
		dPhone := ""
		if driverPhone != nil {
			dPhone = *driverPhone
		}

		fleetDetails = &AssignedFleetDetails{
			FleetID:                 *req.AssignedFleetID,
			VehiclePlateNumber:      *plate,
			DriverName:              dName,
			DriverPhone:             dPhone,
			CurrentLatitude:         fLat,
			CurrentLongitude:        fLon,
			EstimatedArrivalMinutes: 8,
		}
	}

	return &req, fleetDetails, nil
}

func (r *postgresRepository) UpdateRequestStatus(ctx context.Context, id uuid.UUID, status string) error {
	query := `
		UPDATE ambulance_requests
		SET status = $1, updated_at = CURRENT_TIMESTAMP
		WHERE id = $2
	`
	_, err := r.pool.Exec(ctx, query, status, id)
	if err != nil {
		return fmt.Errorf("update ambulance request status error: %w", err)
	}
	return nil
}

func (r *postgresRepository) InsertTelemetry(ctx context.Context, fleetID uuid.UUID, lat float64, lon float64) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin telemetry tx error: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	insertQuery := `
		INSERT INTO ambulance_telemetry_locations (id, fleet_id, location, latitude, longitude, recorded_at)
		VALUES ($1, $2, ST_SetSRID(ST_MakePoint($4, $3), 4326), $3, $4, $5)
	`
	now := time.Now()
	if _, err := tx.Exec(ctx, insertQuery, uuid.New(), fleetID, lat, lon, now); err != nil {
		return fmt.Errorf("insert telemetry error: %w", err)
	}

	updateFleetQuery := `
		UPDATE ambulance_fleets
		SET latitude = $1, longitude = $2, current_location = ST_SetSRID(ST_MakePoint($2, $1), 4326),
		    last_location_updated_at = $3, updated_at = CURRENT_TIMESTAMP
		WHERE id = $4
	`
	if _, err := tx.Exec(ctx, updateFleetQuery, lat, lon, now, fleetID); err != nil {
		return fmt.Errorf("update fleet coordinates error: %w", err)
	}

	return tx.Commit(ctx)
}

func (r *postgresRepository) GetFleetByDriverID(ctx context.Context, driverID uuid.UUID) (*Fleet, error) {
	query := `
		SELECT id, vehicle_plate_number, model_name, driver_id, operational_status,
		       is_active, latitude, longitude, last_location_updated_at, created_at, updated_at
		FROM ambulance_fleets
		WHERE driver_id = $1
	`
	row := r.pool.QueryRow(ctx, query, driverID)
	var f Fleet
	err := row.Scan(
		&f.ID,
		&f.VehiclePlateNumber,
		&f.ModelName,
		&f.DriverID,
		&f.OperationalStatus,
		&f.IsActive,
		&f.Latitude,
		&f.Longitude,
		&f.LastLocationUpdatedAt,
		&f.CreatedAt,
		&f.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrFleetNotFound
		}
		return nil, fmt.Errorf("get fleet by driver error: %w", err)
	}
	return &f, nil
}
