-- 0007_gateway_nonce_claims: durable replay protection for signed x402 authorizations.
CREATE TABLE gateway_nonce_claims (
  payer      TEXT NOT NULL CHECK (payer ~ '^0x[0-9a-f]{40}$'),
  nonce      TEXT NOT NULL CHECK (nonce ~ '^0x[0-9a-f]{64}$'),
  claimed_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (payer, nonce)
);
