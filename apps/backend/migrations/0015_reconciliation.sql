-- Track attempts to resolve UNKNOWN payments without releasing their holds (D-18).
ALTER TABLE payments
  ADD COLUMN submitted_block_hint BIGINT CHECK (submitted_block_hint >= 0),
  ADD COLUMN recon_attempts INT NOT NULL DEFAULT 0 CHECK (recon_attempts >= 0),
  ADD COLUMN recon_last_checked_at TIMESTAMPTZ,
  ADD COLUMN recon_auth_state BOOLEAN,
  ADD COLUMN recon_last_error TEXT,
  ADD COLUMN recon_next_check_at TIMESTAMPTZ;

CREATE INDEX payments_unknown_due
  ON payments (recon_next_check_at NULLS FIRST, updated_at, id)
  WHERE state = 'UNKNOWN';
