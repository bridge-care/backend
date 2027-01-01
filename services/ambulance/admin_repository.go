package ambulance

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/bridge-care/backend/internal/platform/audit"
	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/platform/identitycopy"
)

func (r *Repository) ListAdminFleets(ctx context.Context) ([]FleetItem, error) {
	rows, err := r.pool.Query(ctx, `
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
		ORDER BY f.is_active DESC, f.vehicle_plate_number ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("list admin fleets error: %w", err)
	}
	defer rows.Close()

	items := make([]FleetItem, 0)
	for rows.Next() {
		item, scanErr := scanFleetRow(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (r *Repository) CreateFleet(ctx context.Context, actor audit.Actor, driverID uuid.UUID, req *CreateFleetRequest) (*FleetItem, error) {
	if err := r.waitForDriver(ctx, driverID); err != nil {
		return nil, err
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	driverName, err := r.verifyActiveDriver(ctx, tx, driverID)
	if err != nil {
		return nil, err
	}
	row := tx.QueryRow(ctx, `
		INSERT INTO ambulance_fleets (
			vehicle_plate_number, model_name, driver_id, operational_status, is_active,
			current_location, latitude, longitude
		) VALUES (
			$1, $2, $3, $4::ambulance_operational_status_enum, TRUE,
			CASE WHEN $5::double precision IS NOT NULL AND $6::double precision IS NOT NULL THEN ST_SetSRID(ST_MakePoint($6::double precision, $5::double precision), 4326) ELSE NULL END,
			$5::double precision, $6::double precision
		)
		RETURNING id, vehicle_plate_number, model_name, driver_id, $7::text,
		          operational_status::text, is_active, latitude, longitude, last_location_updated_at
	`, req.VehiclePlateNumber, req.ModelName, driverID, req.OperationalStatus, req.Latitude, req.Longitude, driverName)

	item, err := scanFleetRow(row)
	if err != nil {
		if database.ErrorCode(err) == "23505" {
			return nil, ErrFleetConflict
		}
		return nil, fmt.Errorf("create fleet error: %w", err)
	}
	if err := audit.Append(ctx, tx, "ambulance", actor.Entry("FLEET_CREATED", "AMBULANCE_FLEET", item.ID.String(), map[string]any{"driver_id": item.DriverID})); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &item, nil
}

func (r *Repository) UpdateFleet(ctx context.Context, actor audit.Actor, id uuid.UUID, newDriverID *uuid.UUID, req *UpdateFleetRequest) (*FleetItem, error) {
	var driverErr error
	if newDriverID != nil {
		currentStatus, err := scanFleetStatus(r.pool.QueryRow(ctx, fleetStatusQuery, id))
		if err != nil {
			return nil, err
		}
		if err := guardActiveFleetMutation(currentStatus, newDriverID, req); err != nil {
			return nil, err
		}
		driverErr = r.waitForDriver(ctx, *newDriverID)
		if driverErr != nil && !errors.Is(driverErr, ErrDriverInvalid) {
			return nil, driverErr
		}
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin update fleet tx error: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	currentStatus, err := lockFleetStatusTx(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	if err := guardActiveFleetMutation(currentStatus, newDriverID, req); err != nil {
		return nil, err
	}
	if driverErr != nil {
		return nil, driverErr
	}
	if newDriverID != nil {
		if _, err := r.verifyActiveDriver(ctx, tx, *newDriverID); err != nil {
			return nil, err
		}
	}

	item, err := execFleetUpdateTx(ctx, tx, id, newDriverID, req)
	if err != nil {
		return nil, err
	}
	if err := audit.Append(ctx, tx, "ambulance", actor.Entry("FLEET_UPDATED", "AMBULANCE_FLEET", id.String(), map[string]any{"status": item.OperationalStatus, "is_active": item.IsActive})); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit update fleet tx error: %w", err)
	}
	return item, nil
}

func (r *Repository) DeactivateFleet(ctx context.Context, actor audit.Actor, id uuid.UUID) (*FleetItem, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin deactivate fleet tx error: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	currentStatus, err := lockFleetStatusTx(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	if currentStatus == "ASSIGNED" || currentStatus == "DISPATCHED" {
		return nil, ErrFleetBusy
	}

	row := tx.QueryRow(ctx, `
		WITH updated AS (
			UPDATE ambulance_fleets
			SET is_active = FALSE, operational_status = 'OFF_DUTY', updated_at = CURRENT_TIMESTAMP
			WHERE id = $1
			RETURNING id, vehicle_plate_number, model_name, driver_id, operational_status, is_active, latitude, longitude, last_location_updated_at
		)
		SELECT f.id, f.vehicle_plate_number, f.model_name, f.driver_id, u.full_name,
		       f.operational_status::text, f.is_active, f.latitude, f.longitude, f.last_location_updated_at
		FROM updated f
		JOIN ambulance_users u ON u.id = f.driver_id
	`, id)
	item, err := scanFleetRow(row)
	if err != nil {
		return nil, fmt.Errorf("deactivate fleet error: %w", err)
	}
	if err := audit.Append(ctx, tx, "ambulance", actor.Entry("FLEET_DEACTIVATED", "AMBULANCE_FLEET", id.String(), map[string]any{"is_active": false})); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit deactivate fleet error: %w", err)
	}
	return &item, nil
}

func (r *Repository) waitForDriver(ctx context.Context, driverID uuid.UUID) error {
	err := identitycopy.WaitForMatch(ctx, r.pool, `SELECT 1 FROM ambulance_users WHERE id=$1`, driverID)
	if errors.Is(err, identitycopy.ErrNotReady) {
		return ErrDriverInvalid
	}
	return err
}

func (r *Repository) verifyActiveDriver(ctx context.Context, tx pgx.Tx, driverID uuid.UUID) (string, error) {
	var fullName string
	var valid bool
	err := tx.QueryRow(ctx, `SELECT full_name,is_active AND role='AMBULANCE_DRIVER' FROM ambulance_users WHERE id=$1 FOR SHARE`, driverID).Scan(&fullName, &valid)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", identitycopy.ErrNotReady
	}
	if err == nil && !valid {
		return "", ErrDriverInvalid
	}
	return fullName, err
}

const fleetStatusQuery = `SELECT operational_status::text FROM ambulance_fleets WHERE id = $1`

func lockFleetStatusTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) (string, error) {
	return scanFleetStatus(tx.QueryRow(ctx, fleetStatusQuery+` FOR UPDATE`, id))
}

func scanFleetStatus(row pgx.Row) (string, error) {
	var status string
	err := row.Scan(&status)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", ErrFleetNotFound
		}
		return "", fmt.Errorf("read fleet status error: %w", err)
	}
	return status, nil
}

func guardActiveFleetMutation(currentStatus string, newDriverID *uuid.UUID, req *UpdateFleetRequest) error {
	if currentStatus != "ASSIGNED" && currentStatus != "DISPATCHED" {
		return nil
	}
	if (req.OperationalStatus != nil && *req.OperationalStatus != currentStatus) || (req.IsActive != nil && !*req.IsActive) || newDriverID != nil {
		return ErrFleetBusy
	}
	return nil
}

func execFleetUpdateTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, newDriverID *uuid.UUID, req *UpdateFleetRequest) (*FleetItem, error) {
	row := tx.QueryRow(ctx, `
		WITH updated AS (
			UPDATE ambulance_fleets
			SET vehicle_plate_number = COALESCE($2::text, vehicle_plate_number),
			    model_name = COALESCE($3::text, model_name),
			    driver_id = COALESCE($4::uuid, driver_id),
			    operational_status = COALESCE($5::ambulance_operational_status_enum, operational_status),
			    is_active = COALESCE($6::boolean, is_active),
			    updated_at = CURRENT_TIMESTAMP
			WHERE id = $1
			RETURNING id, vehicle_plate_number, model_name, driver_id, operational_status, is_active, latitude, longitude, last_location_updated_at
		)
		SELECT f.id, f.vehicle_plate_number, f.model_name, f.driver_id, u.full_name,
		       f.operational_status::text, f.is_active, f.latitude, f.longitude, f.last_location_updated_at
		FROM updated f
		JOIN ambulance_users u ON u.id = f.driver_id
	`, id, req.VehiclePlateNumber, req.ModelName, newDriverID, req.OperationalStatus, req.IsActive)

	item, err := scanFleetRow(row)
	if err != nil {
		if database.ErrorCode(err) == "23505" {
			return nil, ErrFleetConflict
		}
		return nil, fmt.Errorf("update fleet error: %w", err)
	}
	return &item, nil
}

func scanFleetRow(row pgx.Row) (FleetItem, error) {
	var it FleetItem
	err := row.Scan(
		&it.ID, &it.VehiclePlateNumber, &it.ModelName, &it.DriverID, &it.DriverName,
		&it.OperationalStatus, &it.IsActive, &it.Latitude, &it.Longitude, &it.LastLocationUpdatedAt,
	)
	return it, err
}
