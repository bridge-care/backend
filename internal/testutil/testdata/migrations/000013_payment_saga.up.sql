ALTER TYPE ambulance_request_status_enum ADD VALUE IF NOT EXISTS 'REQUIRES_REFUND';
ALTER TYPE ambulance_request_status_enum ADD VALUE IF NOT EXISTS 'REFUNDED';

LOCK TABLE home_care_bookings, consultations, ambulance_requests, payments, financial_ledger_entries IN EXCLUSIVE MODE;

ALTER TABLE payments
    ADD COLUMN patient_id UUID,
    ADD COLUMN settlement_announced_at TIMESTAMPTZ,
    ADD COLUMN settlement_retry_count INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN snap_claim_id UUID,
    ADD COLUMN snap_claim_until TIMESTAMPTZ;

ALTER TABLE home_care_bookings ADD COLUMN paid_at TIMESTAMPTZ, ADD COLUMN refund_reason VARCHAR(64);
ALTER TABLE consultations ADD COLUMN paid_at TIMESTAMPTZ, ADD COLUMN refund_reason VARCHAR(64);
ALTER TABLE ambulance_requests
    ADD COLUMN paid_at TIMESTAMPTZ,
    ADD COLUMN refund_reason VARCHAR(64),
    ADD COLUMN billing_status VARCHAR(8) NOT NULL DEFAULT 'NONE' CHECK (billing_status IN ('NONE', 'PENDING', 'ISSUED')),
    ADD COLUMN billing_attempts BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN billing_next_attempt_at TIMESTAMPTZ;

CREATE TABLE payment_orders (
    order_type VARCHAR(12) NOT NULL CHECK (order_type IN ('BOOKING', 'CONSULTATION', 'AMBULANCE')),
    order_ref UUID NOT NULL,
    patient_id UUID NOT NULL,
    status VARCHAR(32) NOT NULL,
    amount NUMERIC(12, 2) NOT NULL,
    refund_reason VARCHAR(64),
    paid_at TIMESTAMPTZ,
    version BIGINT NOT NULL DEFAULT 0,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (order_type, order_ref)
);

CREATE TABLE ledger_opening_balance (
    singleton BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (singleton),
    created_at TIMESTAMPTZ NOT NULL,
    balance_after NUMERIC NOT NULL
);

INSERT INTO ledger_opening_balance (created_at, balance_after)
SELECT max(created_at), SUM(CASE WHEN entry_type = 'CREDIT' THEN amount ELSE -amount END)
FROM financial_ledger_entries HAVING count(*) > 0;

CREATE INDEX idx_ledger_latest ON financial_ledger_entries (created_at DESC, id DESC) INCLUDE (balance_after);
CREATE INDEX idx_payments_patient_created ON payments (patient_id, created_at DESC);
CREATE INDEX idx_ambulance_billing_due ON ambulance_requests (billing_next_attempt_at, id) WHERE billing_status = 'PENDING';

UPDATE home_care_bookings b SET paid_at = x.paid_at FROM (
    SELECT booking_id, min(COALESCE(settlement_time, updated_at)) AS paid_at FROM payments
    WHERE booking_id IS NOT NULL AND (transaction_status IN ('SETTLEMENT', 'CAPTURE') OR settlement_time IS NOT NULL) GROUP BY booking_id
) x WHERE b.id = x.booking_id AND b.status IN ('CONFIRMED', 'IN_TRANSIT', 'IN_SERVICE', 'COMPLETED', 'REQUIRES_REFUND', 'REFUNDED');
UPDATE consultations c SET paid_at = x.paid_at FROM (
    SELECT consultation_id, min(COALESCE(settlement_time, updated_at)) AS paid_at FROM payments
    WHERE consultation_id IS NOT NULL AND (transaction_status IN ('SETTLEMENT', 'CAPTURE') OR settlement_time IS NOT NULL) GROUP BY consultation_id
) x WHERE c.id = x.consultation_id AND c.status IN ('PAID_WAITING_DOCTOR', 'ACTIVE', 'CONSULTATION_ENDED', 'SUMMARY_FILED', 'REQUIRES_REFUND', 'REFUNDED');
UPDATE ambulance_requests a SET paid_at = x.paid_at FROM (
    SELECT ambulance_request_id, min(COALESCE(settlement_time, updated_at)) AS paid_at FROM payments
    WHERE ambulance_request_id IS NOT NULL AND (transaction_status IN ('SETTLEMENT', 'CAPTURE') OR settlement_time IS NOT NULL) GROUP BY ambulance_request_id
) x WHERE a.id = x.ambulance_request_id AND a.status::text IN ('COMPLETED', 'REQUIRES_REFUND', 'REFUNDED');

UPDATE home_care_bookings b SET refund_reason = 'LATE_SETTLEMENT_OVERLAP_REFUND'
WHERE b.status = 'REQUIRES_REFUND' AND EXISTS (
    SELECT 1 FROM payments p JOIN financial_ledger_entries l ON l.payment_id = p.id
    WHERE p.booking_id = b.id AND l.reason_code = 'LATE_SETTLEMENT_OVERLAP_REFUND'
);
UPDATE consultations c SET refund_reason = 'LATE_SETTLEMENT_OVERLAP_REFUND'
WHERE c.status = 'REQUIRES_REFUND' AND EXISTS (
    SELECT 1 FROM payments p JOIN financial_ledger_entries l ON l.payment_id = p.id
    WHERE p.consultation_id = c.id AND l.reason_code = 'LATE_SETTLEMENT_OVERLAP_REFUND'
);

UPDATE ambulance_requests a
SET billing_status = 'ISSUED'
WHERE EXISTS (
    SELECT 1 FROM payments p WHERE p.ambulance_request_id = a.id
    AND (p.payment_token IS NOT NULL OR p.transaction_status IN ('SETTLEMENT', 'CAPTURE') OR p.settlement_time IS NOT NULL)
);
UPDATE ambulance_requests a SET billing_status = 'PENDING', billing_next_attempt_at = CURRENT_TIMESTAMP
WHERE a.status = 'ARRIVED_HOSPITAL' AND a.total_fare > 0 AND a.billing_status = 'NONE';

INSERT INTO payment_orders (order_type, order_ref, patient_id, status, amount, refund_reason, paid_at, version, updated_at)
SELECT o.*, CASE WHEN s.is_called THEN s.last_value ELSE 0 END, CURRENT_TIMESTAMP
FROM (
    SELECT 'BOOKING', id, patient_id, status::text, total_price, refund_reason, paid_at FROM home_care_bookings
    UNION ALL SELECT 'CONSULTATION', id, patient_id, status::text, price, refund_reason, paid_at FROM consultations
    UNION ALL SELECT 'AMBULANCE', id, patient_id, status::text, COALESCE(total_fare, 0), refund_reason, paid_at FROM ambulance_requests
) o CROSS JOIN outbox_seq_seq s;

UPDATE payments p SET patient_id = o.patient_id,
    settlement_time = CASE WHEN p.transaction_status IN ('SETTLEMENT', 'CAPTURE') THEN COALESCE(p.settlement_time, p.updated_at) ELSE p.settlement_time END
FROM payment_orders o
WHERE o.order_type = CASE WHEN p.booking_id IS NOT NULL THEN 'BOOKING' WHEN p.consultation_id IS NOT NULL THEN 'CONSULTATION' ELSE 'AMBULANCE' END
  AND o.order_ref = COALESCE(p.booking_id, p.consultation_id, p.ambulance_request_id);
