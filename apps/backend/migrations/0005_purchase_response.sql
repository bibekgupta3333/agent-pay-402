-- 0005_purchase_response: fields needed to render the catalog-backed API response.
ALTER TABLE purchase_requests
  ADD COLUMN amount BIGINT NOT NULL CHECK (amount > 0),
  ADD COLUMN network TEXT NOT NULL,
  ADD COLUMN asset TEXT NOT NULL,
  ADD COLUMN pay_to TEXT NOT NULL,
  ADD COLUMN payer TEXT,
  ADD COLUMN tx_hash TEXT CHECK (tx_hash IS NULL OR tx_hash ~ '^0x[0-9a-f]{64}$'),
  ADD COLUMN settled_at TIMESTAMPTZ;
