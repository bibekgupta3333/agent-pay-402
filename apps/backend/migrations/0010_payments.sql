-- 0010_payments: buyer payments and append-only state history (D-13..D-17).
CREATE TABLE payments (
  id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  agent_id        UUID NOT NULL REFERENCES agents(id),
  service_id      UUID NOT NULL REFERENCES services(id),
  idempotency_key TEXT NOT NULL,
  state           TEXT NOT NULL CHECK (state IN ('CREATED','APPROVED','DENIED','RESERVED','SIGNED',
                                                 'SUBMITTED','SETTLED','FAILED','UNKNOWN')),
  decision        TEXT CHECK (decision IN ('allow','deny')),
  denial_reason   TEXT,
  request         JSONB NOT NULL,
  amount          BIGINT NOT NULL CHECK (amount > 0),
  network         TEXT NOT NULL,
  asset           TEXT NOT NULL,
  pay_to          TEXT NOT NULL,
  payer           TEXT NOT NULL,
  nonce           BYTEA UNIQUE CHECK (length(nonce) = 32),  -- D-16
  valid_after     TIMESTAMPTZ,
  valid_before    TIMESTAMPTZ,
  signed_payload  JSONB,
  tx_hash         TEXT UNIQUE CHECK (tx_hash ~ '^0x[0-9a-f]{64}$'),
  failure_reason  TEXT,
  version         INT NOT NULL DEFAULT 1,
  created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
  settled_at      TIMESTAMPTZ,
  UNIQUE (agent_id, idempotency_key),
  CHECK (state NOT IN ('SIGNED','SUBMITTED','SETTLED','UNKNOWN')
         OR (nonce IS NOT NULL AND signed_payload IS NOT NULL AND valid_before IS NOT NULL))
);
CREATE INDEX payments_created ON payments (created_at DESC, id DESC);
CREATE INDEX payments_agent   ON payments (agent_id, created_at DESC, id DESC);
CREATE INDEX payments_state   ON payments (state, created_at DESC);
CREATE INDEX payments_service ON payments (service_id, created_at DESC);

-- D-13: APPROVED is an intermediate state within the reservation transaction.
-- A deferred trigger's NEW row can be stale, so check the final stored state.
CREATE FUNCTION check_payment_not_approved() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
  still_approved BOOLEAN;
BEGIN
  EXECUTE format('SELECT EXISTS (SELECT 1 FROM %I.payments WHERE id = $1 AND state = ''APPROVED'')',
                 TG_TABLE_SCHEMA)
    INTO still_approved USING NEW.id;
  IF still_approved THEN
    RAISE EXCEPTION 'payment % cannot commit in APPROVED', NEW.id
      USING ERRCODE = 'check_violation', CONSTRAINT = 'payments_no_committed_approved';
  END IF;
  RETURN NULL;
END $$;

CREATE CONSTRAINT TRIGGER payments_no_committed_approved AFTER INSERT OR UPDATE ON payments
  DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
  WHEN (NEW.state = 'APPROVED') EXECUTE FUNCTION check_payment_not_approved();

CREATE TABLE payment_events (
  id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  payment_id UUID NOT NULL REFERENCES payments(id),
  from_state TEXT,  -- NULL for the creating event
  to_state   TEXT NOT NULL,
  event      TEXT NOT NULL,
  note       TEXT,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX payment_events_payment ON payment_events (payment_id, id);

CREATE TRIGGER payment_events_append_only BEFORE UPDATE OR DELETE ON payment_events
  FOR EACH ROW EXECUTE FUNCTION forbid_mutation();
CREATE TRIGGER payment_events_no_truncate BEFORE TRUNCATE ON payment_events
  FOR EACH STATEMENT EXECUTE FUNCTION forbid_mutation();

ALTER TABLE journal_entries ADD FOREIGN KEY (payment_id) REFERENCES payments(id);
