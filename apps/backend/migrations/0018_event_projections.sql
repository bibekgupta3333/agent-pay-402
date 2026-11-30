-- The M4 stats worker refreshes a singleton snapshot from authoritative payments.
CREATE TABLE payment_event_stats (
    singleton BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (singleton),
    snapshot JSONB NOT NULL,
    refreshed_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
