package ambulance

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/bridge-care/backend/internal/platform/authz"
)

type transitionState struct {
	status, code         string
	patientID            uuid.UUID
	fleetID, driverID    *uuid.UUID
	pickupLat, pickupLon float64
	estimatedDistance    *float64
	createdAt            time.Time
}

func readTransition(ctx context.Context, db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, id uuid.UUID, sub authz.Subject, nextStatus string, lock bool) (transitionState, error) {
	query := `
		SELECT ar.status::text, ar.request_code, ar.patient_id, ar.assigned_fleet_id, f.driver_id,
		       ar.pickup_latitude, ar.pickup_longitude, ar.estimated_distance_km, ar.created_at
		FROM ambulance_requests ar
		LEFT JOIN ambulance_fleets f ON f.id = ar.assigned_fleet_id
		WHERE ar.id = $1
	`
	if lock {
		query += "FOR UPDATE OF ar"
	}
	var state transitionState
	err := db.QueryRow(ctx, query, id).Scan(&state.status, &state.code, &state.patientID, &state.fleetID, &state.driverID,
		&state.pickupLat, &state.pickupLon, &state.estimatedDistance, &state.createdAt)
	if errors.Is(err, pgx.ErrNoRows) {
		if nextStatus == "ARRIVED_HOSPITAL" && sub.Role != "ADMIN" && sub.Role != "DISPATCHER" {
			return state, authz.ErrAccessDenied
		}
		return state, ErrRequestNotFound
	}
	if err != nil {
		return state, fmt.Errorf("read ambulance request for transition: %w", err)
	}
	if err := authorizeStatusTransition(sub, state.patientID, state.driverID, state.status, nextStatus); err != nil {
		return state, err
	}
	if !isAllowedAmbulanceTransition(state.status, nextStatus) {
		return state, ErrInvalidTransition
	}
	return state, nil
}

func (r *Repository) TransitionStatusTx(ctx context.Context, id uuid.UUID, sub authz.Subject, nextStatus string) (*TransitionResult, error) {
	var patientID uuid.UUID
	var contact *CustomerContact
	if nextStatus == "ARRIVED_HOSPITAL" {
		state, err := readTransition(ctx, r.pool, id, sub, nextStatus, false)
		if err != nil {
			return nil, err
		}
		patientID = state.patientID
		contact, err = r.readCustomerContact(ctx, patientID)
		if err != nil {
			return nil, err
		}
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin status tx error: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	state, err := readTransition(ctx, tx, id, sub, nextStatus, true)
	if err != nil {
		return nil, err
	}
	if contact != nil && patientID != state.patientID {
		return nil, ErrInvalidTransition
	}
	if state.status == "ARRIVED_HOSPITAL" && nextStatus == "COMPLETED" {
		var settled bool
		if err := tx.QueryRow(
			ctx,
			"SELECT EXISTS (SELECT 1 FROM payments WHERE ambulance_request_id = $1 AND transaction_status IN ('SETTLEMENT', 'CAPTURE'))",
			id,
		).Scan(&settled); err != nil {
			return nil, fmt.Errorf("verify ambulance payment settlement error: %w", err)
		}
		if !settled {
			return nil, fmt.Errorf("%w: ambulance request requires settled payment before completion", ErrInvalidTransition)
		}
	}

	totalFare := decimal.Zero
	if nextStatus == "ARRIVED_HOSPITAL" {
		totalFare, err = computePostServiceFareTx(ctx, tx, state.fleetID, state.createdAt, state.pickupLon, state.pickupLat, state.estimatedDistance)
		if err != nil {
			return nil, err
		}
	}
	if err := applyFleetLifecycleTx(ctx, tx, state.fleetID, nextStatus); err != nil {
		return nil, err
	}

	if nextStatus == "ARRIVED_HOSPITAL" {
		_, err = tx.Exec(ctx, `
			UPDATE ambulance_requests
			SET status = $1::ambulance_request_status_enum, total_fare = $2, updated_at = CURRENT_TIMESTAMP
			WHERE id = $3
		`, nextStatus, totalFare, id)
	} else {
		_, err = tx.Exec(ctx, `
			UPDATE ambulance_requests
			SET status = $1::ambulance_request_status_enum, updated_at = CURRENT_TIMESTAMP
			WHERE id = $2
		`, nextStatus, id)
	}
	if err != nil {
		return nil, fmt.Errorf("update ambulance request status error: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit status tx error: %w", err)
	}
	return &TransitionResult{
		RequestID:      id,
		RequestCode:    state.code,
		PatientID:      state.patientID,
		FleetID:        state.fleetID,
		PreviousStatus: state.status,
		CurrentStatus:  nextStatus,
		TotalFare:      totalFare,
		contact:        contact,
	}, nil
}

func applyFleetLifecycleTx(ctx context.Context, tx pgx.Tx, fleetID *uuid.UUID, nextStatus string) error {
	if fleetID == nil {
		return nil
	}
	if nextStatus == "EN_ROUTE_PICKUP" {
		_, err := tx.Exec(ctx, `
			UPDATE ambulance_fleets
			SET operational_status = 'DISPATCHED', updated_at = CURRENT_TIMESTAMP
			WHERE id = $1
		`, *fleetID)
		return err
	}
	if nextStatus != "ARRIVED_HOSPITAL" && nextStatus != "CANCELLED" {
		return nil
	}
	var lastLat, lastLon *float64
	var lastTime *time.Time
	_ = tx.QueryRow(ctx, `
		SELECT latitude, longitude, recorded_at
		FROM ambulance_telemetry_locations
		WHERE fleet_id = $1
		ORDER BY recorded_at DESC
		LIMIT 1
	`, *fleetID).Scan(&lastLat, &lastLon, &lastTime)

	_, err := tx.Exec(ctx, `
		UPDATE ambulance_fleets
		SET operational_status = 'AVAILABLE',
		    latitude = COALESCE($2::double precision, latitude),
		    longitude = COALESCE($3::double precision, longitude),
		    current_location = CASE
		        WHEN $2::double precision IS NOT NULL AND $3::double precision IS NOT NULL THEN ST_SetSRID(ST_MakePoint($3::double precision, $2::double precision), 4326)
		        ELSE current_location
		    END,
		    last_location_updated_at = COALESCE($4, last_location_updated_at),
		    updated_at = CURRENT_TIMESTAMP
		WHERE id = $1
	`, *fleetID, lastLat, lastLon, lastTime)
	return err
}

func computePostServiceFareTx(ctx context.Context, tx pgx.Tx, fleetID *uuid.UUID, since time.Time, pLon, pLat float64, fallbackDist *float64) (decimal.Decimal, error) {
	baseFare := decimal.NewFromInt(150000)
	perKMFare := decimal.NewFromInt(15000)
	_ = tx.QueryRow(ctx, `
		SELECT base_fare, per_km_fare
		FROM ambulance_coverage_areas
		WHERE is_active = TRUE AND ST_Contains(boundary, ST_SetSRID(ST_MakePoint($1, $2), 4326))
		LIMIT 1
	`, pLon, pLat).Scan(&baseFare, &perKMFare)

	var points []TelemetryPoint
	if fleetID != nil {
		rows, err := tx.Query(ctx, `
			SELECT latitude, longitude, recorded_at
			FROM ambulance_telemetry_locations
			WHERE fleet_id = $1 AND recorded_at >= $2
			ORDER BY recorded_at ASC
		`, *fleetID, since)
		if err != nil {
			return decimal.Zero, err
		}
		for rows.Next() {
			var pt TelemetryPoint
			if scanErr := rows.Scan(&pt.Latitude, &pt.Longitude, &pt.RecordedAt); scanErr == nil {
				points = append(points, pt)
			}
		}
		rows.Close()
	}

	distKM := AccumulateTelemetryDistanceKM(points)
	if distKM.LessThanOrEqual(decimal.Zero) {
		if fallbackDist != nil && *fallbackDist > 0 {
			distKM = decimal.NewFromFloat(*fallbackDist).Round(2)
		} else {
			distKM = decimal.NewFromInt(1)
		}
	}
	return baseFare.Add(distKM.Mul(perKMFare)).Round(0), nil
}

func authorizeStatusTransition(sub authz.Subject, patientID uuid.UUID, driverID *uuid.UUID, current, next string) error {
	if current == "ARRIVED_HOSPITAL" && next == "COMPLETED" {
		if sub.Role == "ADMIN" {
			return nil
		}
		return authz.ErrAccessDenied
	}
	switch sub.Role {
	case "ADMIN", "DISPATCHER":
		return nil
	case "AMBULANCE_DRIVER":
		if driverID != nil && *driverID == sub.UserID {
			return nil
		}
		return authz.ErrAccessDenied
	case "PATIENT":
		if patientID == sub.UserID && next == "CANCELLED" && (current == "NO_FLEET_AVAILABLE" || current == "SEARCHING_FLEET" || current == "FLEET_ASSIGNED" || current == "EN_ROUTE_PICKUP") {
			return nil
		}
		return authz.ErrAccessDenied
	default:
		return authz.ErrAccessDenied
	}
}

func isAllowedAmbulanceTransition(current, next string) bool {
	switch current {
	case "SEARCHING_FLEET", "NO_FLEET_AVAILABLE":
		return next == "CANCELLED"
	case "FLEET_ASSIGNED":
		return next == "EN_ROUTE_PICKUP" || next == "CANCELLED"
	case "EN_ROUTE_PICKUP":
		return next == "ON_SCENE" || next == "CANCELLED"
	case "ON_SCENE":
		return next == "EN_ROUTE_HOSPITAL" || next == "CANCELLED"
	case "EN_ROUTE_HOSPITAL":
		return next == "ARRIVED_HOSPITAL"
	case "ARRIVED_HOSPITAL":
		return next == "COMPLETED"
	default:
		return false
	}
}
