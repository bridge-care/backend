package payment

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	paymentcontract "github.com/bridge-care/backend/internal/contracts/payment"
	"github.com/bridge-care/backend/internal/platform/ordersaga"
)

func expiryMinutes(req *paymentcontract.CreateSnapTokenRequest) int64 {
	if req.AmbulanceRequestID != nil {
		return 24 * 60
	}
	return 15
}

func (s *Service) CreateSnapTransaction(ctx context.Context, req *paymentcontract.CreateSnapTokenRequest) (*paymentcontract.CreateSnapTokenResponse, error) {
	if err := validateSnapRequest(req); err != nil {
		return nil, err
	}
	wait, cancel := context.WithTimeout(ctx, paymentcontract.SnapTimeout)
	defer cancel()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for wait.Err() == nil {
		claim := uuid.New()
		p, acquired, err := s.repo.reserveSnap(wait, req, claim)
		if err != nil {
			return nil, err
		}
		if p.PaymentToken != nil && p.RedirectURL != nil {
			return &paymentcontract.CreateSnapTokenResponse{OrderID: p.OrderID, Token: *p.PaymentToken, RedirectURL: *p.RedirectURL}, nil
		}
		if acquired {
			return s.issueSnap(wait, req, claim)
		}
		select {
		case <-ticker.C:
		case <-wait.Done():
		}
	}
	return nil, fmt.Errorf("%w: %w", paymentcontract.ErrSnapUnavailable, wait.Err())
}

func (r *Repository) reserveSnap(ctx context.Context, req *paymentcontract.CreateSnapTokenRequest, claim uuid.UUID) (*Payment, bool, error) {
	requested := Payment{OrderID: req.OrderID, BookingID: req.BookingID, ConsultationID: req.ConsultationID, AmbulanceRequestID: req.AmbulanceRequestID}
	var p *Payment
	var acquired bool
	err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		target := requested.target()
		initialStatus := "PENDING_PAYMENT"
		if target.Type == ordersaga.AmbulanceType {
			initialStatus = "ARRIVED_HOSPITAL"
		}
		if _, err := tx.Exec(ctx, `INSERT INTO payment_orders (order_type,order_ref,patient_id,status,amount,version)
          VALUES ($1,$2,$3,$4,$5,0) ON CONFLICT (order_type,order_ref) DO NOTHING`, target.Type, target.Ref, req.PatientID, initialStatus, req.GrossAmount); err != nil {
			return err
		}
		var patient uuid.UUID
		var orderStatus string
		if err := tx.QueryRow(ctx, `SELECT patient_id,status FROM payment_orders WHERE order_type=$1 AND order_ref=$2 FOR SHARE`, target.Type, target.Ref).Scan(&patient, &orderStatus); err != nil {
			return err
		}
		if req.PatientID != patient {
			return ErrValidation
		}
		switch orderStatus {
		case "CANCELLED", "EXPIRED", "REQUIRES_REFUND", "REFUNDED":
			return paymentcontract.ErrOrderNotBillable
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO payments (order_id, booking_id, consultation_id, ambulance_request_id, patient_id, gross_amount, expiry_time)
			VALUES ($1, $2, $3, $4, $5, $6, clock_timestamp() + $7::bigint * INTERVAL '1 minute')
			ON CONFLICT (order_id) DO NOTHING
		`, req.OrderID, req.BookingID, req.ConsultationID, req.AmbulanceRequestID, patient, req.GrossAmount, expiryMinutes(req)); err != nil {
			return err
		}
		var err error
		p, err = r.LockPaymentByOrderIDTx(ctx, tx, req.OrderID)
		if err != nil {
			return err
		}
		if p.target() != requested.target() || !p.GrossAmount.Equal(req.GrossAmount) || p.ownerID != nil && *p.ownerID != patient {
			return ErrValidation
		}
		if p.TransactionStatus != "PENDING" {
			return paymentcontract.ErrOrderNotBillable
		}
		if p.PaymentToken != nil {
			return nil
		}
		tag, err := tx.Exec(ctx, `
			UPDATE payments SET snap_claim_id = $2, snap_claim_until = clock_timestamp() + INTERVAL '2 minutes'
			WHERE order_id = $1 AND (snap_claim_until IS NULL OR snap_claim_until <= clock_timestamp())
		`, req.OrderID, claim)
		acquired = tag.RowsAffected() == 1
		return err
	})
	return p, acquired, err
}

func (s *Service) issueSnap(ctx context.Context, req *paymentcontract.CreateSnapTokenRequest, claim uuid.UUID) (*paymentcontract.CreateSnapTokenResponse, error) {
	issued := *req
	issued.SnapStartsAt = time.Now().UTC().Truncate(time.Second)
	res, issueErr := s.gateway.CreateTransaction(ctx, &issued)
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if issueErr != nil || res == nil || res.Token == "" || res.RedirectURL == "" {
		_, err := s.repo.pool.Exec(saveCtx, `UPDATE payments SET snap_claim_id = NULL, snap_claim_until = NULL WHERE order_id = $1 AND snap_claim_id = $2`, req.OrderID, claim)
		return nil, errors.Join(paymentcontract.ErrSnapUnavailable, issueErr, err)
	}
	tag, err := s.repo.pool.Exec(saveCtx, `
		UPDATE payments
		SET payment_token = $3, redirect_url = $4, expiry_time = $5, snap_claim_id = NULL, snap_claim_until = NULL
		WHERE order_id = $1 AND snap_claim_id = $2 AND payment_token IS NULL AND transaction_status = 'PENDING'
	`, req.OrderID, claim, res.Token, res.RedirectURL, issued.SnapStartsAt.Add(time.Duration(expiryMinutes(&issued))*time.Minute))
	if err != nil || tag.RowsAffected() != 1 {
		return nil, errors.Join(paymentcontract.ErrSnapUnavailable, err)
	}
	return &paymentcontract.CreateSnapTokenResponse{OrderID: req.OrderID, Token: res.Token, RedirectURL: res.RedirectURL}, nil
}
