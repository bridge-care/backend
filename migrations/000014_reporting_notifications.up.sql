LOCK TABLE users, healthcare_providers, home_care_bookings, consultations, ambulance_requests, ambulance_fleets, financial_ledger_entries IN EXCLUSIVE MODE;

ALTER TABLE audit_logs ADD COLUMN event_id UUID UNIQUE;
ALTER TABLE ambulance_requests ADD COLUMN billing_audited BOOLEAN NOT NULL DEFAULT FALSE;

UPDATE ambulance_requests a SET billing_audited = TRUE
WHERE EXISTS (
    SELECT 1 FROM audit_logs l WHERE l.entity_type = 'PAYMENT' AND l.entity_id = 'ORDER-' || a.request_code AND l.action = 'AMBULANCE_BILLED'
) OR EXISTS (
    SELECT 1 FROM outbox e WHERE e.source = 'ambulance' AND e.name = 'audit_recorded'
      AND e.payload->>'action' = 'AMBULANCE_BILLED' AND e.payload->>'entity_id' = 'ORDER-' || a.request_code
);

CREATE TABLE reporting_orders (
    order_type TEXT NOT NULL,
    order_ref UUID NOT NULL,
    status TEXT NOT NULL,
    version BIGINT NOT NULL,
    PRIMARY KEY (order_type, order_ref)
);
CREATE INDEX idx_reporting_orders_type_status ON reporting_orders (order_type, status);
CREATE TABLE reporting_providers (
    id UUID PRIMARY KEY,
    verification_status TEXT NOT NULL,
    version BIGINT NOT NULL
);
CREATE TABLE reporting_fleets (
    id UUID PRIMARY KEY,
    operational_status TEXT NOT NULL,
    is_active BOOLEAN NOT NULL,
    version BIGINT NOT NULL
);
CREATE TABLE reporting_ledger (
    singleton BOOLEAN PRIMARY KEY CHECK (singleton),
    balance_after NUMERIC NOT NULL,
    version BIGINT NOT NULL
);

CREATE TABLE notification_users (
    id UUID PRIMARY KEY,
    email TEXT NOT NULL,
    is_active BOOLEAN NOT NULL,
    version BIGINT NOT NULL
);
CREATE TABLE notification_orders (
    order_type TEXT NOT NULL,
    order_ref UUID NOT NULL,
    patient_id UUID NOT NULL,
    order_code TEXT NOT NULL,
    version BIGINT NOT NULL,
    PRIMARY KEY (order_type, order_ref)
);
CREATE TABLE notification_deliveries (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    order_type TEXT NOT NULL,
    order_ref UUID NOT NULL,
    event_name TEXT NOT NULL,
    channel TEXT NOT NULL CHECK (channel IN ('EMAIL', 'FCM')),
    status TEXT NOT NULL CHECK (status IN ('PENDING', 'SENT', 'SKIPPED', 'FAILED')),
    attempts INTEGER NOT NULL DEFAULT 0,
    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    claim_id UUID,
    claim_until TIMESTAMPTZ,
    push_after UUID,
    UNIQUE (order_type, order_ref, event_name, channel)
);
CREATE TABLE notification_push_receipts (
    delivery_id UUID NOT NULL REFERENCES notification_deliveries(id) ON DELETE CASCADE,
    device_id UUID NOT NULL,
    PRIMARY KEY (delivery_id, device_id)
);
CREATE INDEX idx_notification_deliveries_due ON notification_deliveries (next_attempt_at, id) WHERE status = 'PENDING';

WITH orders AS (
    SELECT 'BOOKING' AS order_type, id, patient_id, booking_code AS order_code, status::text FROM home_care_bookings
    UNION ALL SELECT 'CONSULTATION', id, patient_id, consultation_code, status::text FROM consultations
    UNION ALL SELECT 'AMBULANCE', id, patient_id, request_code, status::text FROM ambulance_requests
), baseline AS (
    SELECT CASE WHEN is_called THEN last_value ELSE 0 END AS version FROM outbox_seq_seq
), order_copies AS (
    INSERT INTO reporting_orders SELECT order_type, id, status, version FROM orders CROSS JOIN baseline
)
INSERT INTO notification_orders SELECT order_type, id, patient_id, order_code, version FROM orders CROSS JOIN baseline;

INSERT INTO reporting_providers
SELECT id, verification_status, CASE WHEN is_called THEN last_value ELSE 0 END FROM healthcare_providers CROSS JOIN outbox_seq_seq;
INSERT INTO reporting_fleets
SELECT id, operational_status, is_active, CASE WHEN is_called THEN last_value ELSE 0 END FROM ambulance_fleets CROSS JOIN outbox_seq_seq;
INSERT INTO notification_users
SELECT id, email, is_active, CASE WHEN is_called THEN last_value ELSE 0 END FROM users CROSS JOIN outbox_seq_seq;
INSERT INTO reporting_ledger
SELECT TRUE, COALESCE((SELECT SUM(CASE WHEN entry_type = 'CREDIT' THEN amount ELSE -amount END) FROM financial_ledger_entries), 0),
       CASE WHEN is_called THEN last_value ELSE 0 END FROM outbox_seq_seq;

CREATE FUNCTION append_fleet_changed() RETURNS trigger LANGUAGE plpgsql AS $fn$
BEGIN
    IF TG_OP = 'UPDATE' AND OLD.operational_status IS NOT DISTINCT FROM NEW.operational_status
        AND OLD.is_active IS NOT DISTINCT FROM NEW.is_active THEN
        RETURN NEW;
    END IF;
    PERFORM pg_advisory_xact_lock(hashtextextended('ambulance:' || NEW.id::text, 0));
    INSERT INTO outbox (id, source, name, aggregate_id, payload)
    VALUES (gen_random_uuid(), 'ambulance', 'fleet_changed', NEW.id::text,
        jsonb_build_object('id', NEW.id, 'operational_status', NEW.operational_status, 'is_active', NEW.is_active));
    RETURN NEW;
END;
$fn$;
CREATE TRIGGER ambulance_fleet_changed AFTER INSERT OR UPDATE OF operational_status, is_active ON ambulance_fleets
FOR EACH ROW EXECUTE FUNCTION append_fleet_changed();
