-- 0011_idempotency: per-agent claims, lease ownership, and durable replies (D-15).
CREATE TABLE idempotency_keys (
  agent_id     UUID NOT NULL REFERENCES agents(id),
  key          TEXT NOT NULL CHECK (length(key) > 0),
  request_hash BYTEA NOT NULL CHECK (length(request_hash) = 32),
  status       TEXT NOT NULL CHECK (status IN ('in_progress', 'completed')),
  lease_token  UUID,
  locked_until TIMESTAMPTZ,
  status_code  INT CHECK (status_code BETWEEN 100 AND 599),
  response     JSON,  -- Preserve the exact JSON sent to the client.
  payment_id   UUID REFERENCES payments(id),
  created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  expires_at   TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (agent_id, key),
  CHECK (
    (status = 'in_progress' AND lease_token IS NOT NULL AND locked_until IS NOT NULL
                            AND status_code IS NULL AND response IS NULL)
    OR
    (status = 'completed' AND lease_token IS NULL AND locked_until IS NULL
                          AND status_code IS NOT NULL AND response IS NOT NULL)
  )
);
CREATE INDEX idempotency_keys_expiry ON idempotency_keys (expires_at) WHERE status = 'completed';
