-- 0004_purchase_requests: durable, idempotent records for the M1 purchase API slice.
-- M2 expands this record into the full payments/state-machine model.
CREATE TABLE purchase_requests (
  id              UUID PRIMARY KEY,
  agent_id        UUID NOT NULL REFERENCES agents(id),
  service_id      UUID NOT NULL REFERENCES services(id),
  idempotency_key TEXT NOT NULL CHECK (length(idempotency_key) BETWEEN 1 AND 128),
  request_hash    BYTEA NOT NULL CHECK (length(request_hash) = 32),
  request         JSONB NOT NULL,
  state           TEXT NOT NULL CHECK (state IN ('PENDING', 'SETTLED')),
  response        JSONB,
  created_at      TIMESTAMPTZ NOT NULL,
  updated_at      TIMESTAMPTZ NOT NULL,
  UNIQUE (agent_id, idempotency_key)
);

CREATE INDEX purchase_requests_agent_created ON purchase_requests (agent_id, created_at DESC, id DESC);
