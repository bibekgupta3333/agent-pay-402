-- 0003_agents: agents, their API keys and their wallets (D-20, D-21, docs/data-model.md §2.1).
-- Budgets are not here: they arrive with the ledger (M2, D-11) so the counters and the journal
-- are created together.

-- D-09: the append-only guard used by the ledger and history tables of later migrations.
CREATE FUNCTION forbid_mutation() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  RAISE EXCEPTION '% is append-only (D-09)', TG_TABLE_NAME USING ERRCODE = 'restrict_violation';
END $$;

-- ids are UUIDv7 made in Go (time-ordered, so the (created_at, id) cursor sorts cheaply);
-- gen_random_uuid() is only a fallback for hand-written SQL.
CREATE TABLE agents (
  id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  name       TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 64),
  status     TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','paused')),       -- D-20
  version    INT  NOT NULL DEFAULT 1,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX agents_name_lower ON agents (lower(name));   -- "Bot" and "bot" are one name
CREATE INDEX agents_created ON agents (created_at DESC, id DESC);  -- admin list, newest first

CREATE TABLE agent_api_keys (
  id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  agent_id   UUID NOT NULL REFERENCES agents(id),
  key_hash   BYTEA NOT NULL UNIQUE CHECK (length(key_hash) = 32),  -- sha256(key); the key is shown once (D-20)
  prefix     TEXT NOT NULL,                                        -- "apk_test_5J3m" for display
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  revoked_at TIMESTAMPTZ
);
CREATE INDEX agent_api_keys_agent ON agent_api_keys (agent_id);

CREATE TABLE wallets (                                -- one testnet EOA per agent (D-21)
  agent_id      UUID PRIMARY KEY REFERENCES agents(id),
  address       TEXT NOT NULL UNIQUE CHECK (address ~ '^0x[0-9a-f]{40}$'),
  encrypted_key BYTEA NOT NULL,                       -- AES-256-GCM ciphertext+tag of the secp256k1 key
  key_nonce     BYTEA NOT NULL CHECK (length(key_nonce) = 12),  -- GCM nonce (not the EIP-3009 nonce)
  key_version   INT  NOT NULL DEFAULT 1,              -- which master key (env) encrypted it
  created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
