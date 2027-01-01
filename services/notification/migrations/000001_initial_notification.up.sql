CREATE TABLE device_tokens (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL,
    fcm_token VARCHAR(512) NOT NULL,
    device_type VARCHAR(10) NOT NULL DEFAULT 'WEB',
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT uq_device_tokens_user_fcm UNIQUE (user_id, fcm_token)
);

CREATE INDEX idx_device_tokens_user_id ON device_tokens(user_id);
CREATE INDEX idx_device_tokens_active ON device_tokens(is_active) WHERE is_active = TRUE;

CREATE TABLE notification_logs (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID,
    channel VARCHAR(10) NOT NULL,
    recipient VARCHAR(120) NOT NULL,
    title VARCHAR(150) NOT NULL,
    content TEXT NOT NULL,
    status VARCHAR(20) NOT NULL,
    error_reason TEXT DEFAULT '',
    sent_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX idx_notification_logs_user ON notification_logs(user_id);
CREATE INDEX idx_notification_logs_sent_at ON notification_logs(sent_at DESC);

CREATE INDEX idx_notification_logs_cursor ON notification_logs (sent_at DESC, id DESC);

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

CREATE TABLE outbox (
    id UUID PRIMARY KEY,
    seq BIGINT GENERATED ALWAYS AS IDENTITY,
    source VARCHAR(30) NOT NULL,
    name VARCHAR(50) NOT NULL,
    aggregate_id VARCHAR(64) NOT NULL,
    payload JSONB NOT NULL,
    trace_context JSONB NOT NULL DEFAULT '{}'::jsonb,
    occurred_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    last_error TEXT,
    published_at TIMESTAMPTZ,
    CONSTRAINT uq_outbox_seq UNIQUE (seq)
);

CREATE INDEX idx_outbox_pending
    ON outbox (seq)
    WHERE published_at IS NULL;

CREATE INDEX idx_outbox_published
    ON outbox (published_at)
    WHERE published_at IS NOT NULL;

CREATE TABLE inbox (
    consumer VARCHAR(60) NOT NULL,
    event_id UUID NOT NULL,
    processed_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT pk_inbox PRIMARY KEY (consumer, event_id)
);

CREATE INDEX idx_inbox_processed
    ON inbox (processed_at);

CREATE TABLE dead_events (
    consumer VARCHAR(60) NOT NULL,
    event_id UUID NOT NULL,
    source VARCHAR(30) NOT NULL,
    name VARCHAR(50) NOT NULL,
    envelope JSONB NOT NULL,
    attempts INTEGER NOT NULL CHECK (attempts > 0),
    last_error TEXT NOT NULL,
    occurred_at TIMESTAMPTZ NOT NULL,
    failed_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT pk_dead_events PRIMARY KEY (consumer, event_id)
);

CREATE INDEX idx_dead_events_failed
    ON dead_events (failed_at);
