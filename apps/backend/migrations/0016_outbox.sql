-- 0016_outbox: durable events written in the payment transaction (D-25).
CREATE TABLE outbox_events (
  id               UUID PRIMARY KEY,
  type             TEXT NOT NULL CHECK (type IN ('payment.settled', 'payment.failed',
                                                 'payment.denied', 'payment.unknown')),
  payment_id       UUID NOT NULL REFERENCES payments(id),
  payload          JSONB NOT NULL,
  created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
  published_at     TIMESTAMPTZ,
  claimed_by       TEXT,
  claimed_until    TIMESTAMPTZ,
  publish_attempts INT NOT NULL DEFAULT 0,
  last_error       TEXT
);

CREATE INDEX outbox_unpublished ON outbox_events (created_at, id) WHERE published_at IS NULL;

-- Every committed payment outcome emits its frozen event, including outcomes
-- reached by reconciliation or recovery. An outbox failure aborts the write.
CREATE FUNCTION emit_payment_outbox_event() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
  event_id UUID := gen_random_uuid();
BEGIN
  EXECUTE format('INSERT INTO %I.outbox_events (id, type, payment_id, payload, created_at)
                  VALUES ($1, $2, $3, $4, $5)', TG_TABLE_SCHEMA)
    USING event_id, 'payment.' || lower(NEW.state), NEW.id,
          jsonb_strip_nulls(jsonb_build_object(
            'event_id', event_id, 'payment_id', NEW.id, 'agent_id', NEW.agent_id,
            'service_id', NEW.service_id, 'state', NEW.state, 'amount', NEW.amount::text,
            'network', NEW.network, 'asset', NEW.asset, 'tx_hash', NEW.tx_hash,
            'reason', COALESCE(NEW.denial_reason, NEW.failure_reason),
            'occurred_at', NEW.updated_at
          )), NEW.updated_at;
  RETURN NEW;
END $$;

CREATE TRIGGER payments_emit_outbox_event AFTER UPDATE OF state ON payments
  FOR EACH ROW WHEN (OLD.state IS DISTINCT FROM NEW.state
    AND NEW.state IN ('SETTLED', 'FAILED', 'DENIED', 'UNKNOWN'))
  EXECUTE FUNCTION emit_payment_outbox_event();
