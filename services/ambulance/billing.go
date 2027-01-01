package ambulance

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/bridge-care/backend/internal/platform/events"
	"github.com/bridge-care/backend/internal/platform/ordersaga"
)

type billingClaim struct {
	TransitionResult
	attempts int64
}

func (r *Repository) claimBilling(ctx context.Context, id *uuid.UUID) (*billingClaim, error) {
	var claim billingClaim
	err := r.pool.QueryRow(ctx, `
		WITH due AS (
			SELECT id FROM ambulance_requests WHERE billing_status = 'PENDING' AND paid_at IS NULL
			AND billing_next_attempt_at <= clock_timestamp() AND ($1::uuid IS NULL OR id = $1)
			ORDER BY billing_next_attempt_at, id LIMIT 1 FOR UPDATE SKIP LOCKED
		)
		UPDATE ambulance_requests a SET billing_attempts = billing_attempts + 1,
		    billing_next_attempt_at = clock_timestamp() + INTERVAL '3 minutes'
		FROM due WHERE a.id = due.id
		RETURNING a.id, a.request_code, a.patient_id, a.status::text, a.total_fare, a.billing_attempts
	`, id).Scan(&claim.RequestID, &claim.RequestCode, &claim.PatientID, &claim.CurrentStatus, &claim.TotalFare, &claim.attempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	claim.PreviousStatus = claim.CurrentStatus
	return &claim, nil
}

func (s *Service) tryBilling(ctx context.Context, id *uuid.UUID) (*billingClaim, *PostServicePayment, error) {
	claim, err := s.repo.claimBilling(ctx, id)
	if err != nil || claim == nil {
		return claim, nil, err
	}
	pay, issueErr := s.issuePostServicePayment(ctx, &claim.TransitionResult)
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if issueErr != nil {
		delay := min(int64(300), int64(1)<<min(claim.attempts, 9))
		tag, err := s.repo.pool.Exec(finish, `
			UPDATE ambulance_requests SET billing_next_attempt_at = clock_timestamp() + $3::bigint * INTERVAL '1 second'
			WHERE id = $1 AND billing_attempts = $2 AND billing_status = 'PENDING' AND paid_at IS NULL
		`, claim.RequestID, claim.attempts, delay)
		if err == nil && tag.RowsAffected() == 0 {
			return claim, nil, nil
		}
		return claim, nil, errors.Join(issueErr, err)
	}
	err = pgx.BeginFunc(finish, s.repo.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(finish, `
		UPDATE ambulance_requests SET billing_status = 'ISSUED', billing_next_attempt_at = NULL
		WHERE id = $1 AND billing_attempts = $2 AND billing_status = 'PENDING' AND paid_at IS NULL RETURNING status::text
	`, claim.RequestID, claim.attempts).Scan(&claim.CurrentStatus); err != nil {
			return err
		}
		return ordersaga.AuditAmbulanceBilling(finish, tx, claim.RequestID, pay.OrderID)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return claim, nil, nil
	}
	if err != nil {
		return claim, nil, fmt.Errorf("finish ambulance billing: %w", err)
	}
	return claim, pay, nil
}

func (s *Service) RunBilling(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		claim, pay, err := s.tryBilling(ctx, nil)
		if err != nil && ctx.Err() == nil {
			slog.Error("ambulance_billing_failed", "error", err.Error())
		}
		if pay != nil {
			s.publishStatusUpdate(ctx, &claim.TransitionResult, pay)
		}
		if claim == nil || err != nil {
			select {
			case <-ctx.Done():
			case <-ticker.C:
			}
		}
	}
}

func PaymentSubscription() events.Subscription {
	return ordersaga.Ambulance.Subscription(ordersaga.AuditChange("ambulance"))
}
