-- Durable consumer deduplication, audit events and dead letters.
CREATE TABLE processed_events (
    consumer TEXT NOT NULL,
    event_id UUID NOT NULL,
    processed_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (consumer, event_id)
);

CREATE TABLE audit_sink_events (
    event_id UUID PRIMARY KEY,
    subject TEXT NOT NULL,
    payload JSONB NOT NULL,
    recorded_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE event_dead_letters (
    consumer TEXT NOT NULL,
    delivery_key TEXT NOT NULL,
    event_id UUID,
    stream TEXT NOT NULL,
    stream_sequence NUMERIC(20, 0) NOT NULL CHECK (stream_sequence > 0),
    deliveries NUMERIC(20, 0) NOT NULL CHECK (deliveries > 0),
    subject TEXT,
    payload BYTEA,
    reason TEXT NOT NULL,
    recorded_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (consumer, delivery_key)
);
