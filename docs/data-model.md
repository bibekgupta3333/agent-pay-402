# AgentPay Data Model

Builds on [design-decisions.md](design-decisions.md) (`D-xx`). Related: [architecture.md](architecture.md),
[system-design.md](system-design.md), [api-design.md](api-design.md), [testing.md](testing.md).

One PostgreSQL 16 database (D-31). Everything that moves money happens in one `store.WithTx` transaction at
`READ COMMITTED`; safety comes from conditional updates, unique constraints and a few triggers, not from
locks in Go.

| Rule | How |
|------|-----|
| Money is `BIGINT` atomic USDC units, never `NUMERIC`/float (D-08) | Column type + `CHECK (amount > 0)` where it applies |
| IDs are `UUID`, generated in Go as UUIDv7 (time-ordered) | `DEFAULT gen_random_uuid()` is only a fallback for hand-written SQL |
| Timestamps are `TIMESTAMPTZ`, UTC | Logic-bearing times (`valid_before`, `recon_next_check_at`) come from `clock.Clock` (D-32), not `now()` |
| Addresses / hashes are lowercase hex `TEXT` | `CHECK` regex; EIP-3009 nonce is raw `BYTEA` (32 bytes) |
| Ledger and history are append-only (D-09) | `forbid_mutation()` trigger on `journal_entries`, `postings`, `payment_events` |
| `budgets` is the fast path, the ledger is the truth (D-11) | Same transaction; audit query §4.7 must return zero rows |
| Nothing money-related lives in Redis or NATS (D-12, D-42, D-43) | Redis holds only rate-limit buckets and catalog/stats caches; NATS carries copies of outbox rows. Losing either loses no money state |

## 1. Migrations

Our own runner in `internal/store` (D-29): SQL files embedded with `//go:embed migrations/*.sql`, applied in
order at startup, forward only (no down files; fix forward with a new file).

```sql
CREATE TABLE IF NOT EXISTS schema_migrations (
  version    INT PRIMARY KEY,               -- 1 for 0001_init.sql
  name       TEXT NOT NULL,
  checksum   BYTEA NOT NULL,                -- sha256 of the file; a changed applied file fails startup
  applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
```

The runner takes `pg_advisory_lock(4020001)` so two `agentpayd` instances never migrate at once, runs each
file in its own transaction together with its `schema_migrations` row, and `/readyz` stays `503` until all
embedded versions are applied.

| File | Milestone | Contents |
|------|-----------|----------|
| `0001_init.sql` | M0 | Baseline: the `pgcrypto` extension (shipped before any domain table) |
| `0002_catalog.sql` | M1 | `merchants`, `services` (§2.1) and the demo merchant plus the five catalog services (§2.2, D-24) |
| `0003_agents.sql` | M1 | `forbid_mutation()`, `agents` (+ `agents_created` index for the admin list cursor), `agent_api_keys`, `wallets` (§2.1) |
| `0004_purchase_requests.sql` | M1 | Durable purchase request and per-agent idempotency claim; M2 expands this into payments and generic idempotency records |
| `0005_purchase_response.sql` | M1 | Catalog price/network fields plus optional settlement details and stored upstream response |
| `0006_purchase_unknown.sql` | M1 | Distinguishes durable in-flight `PENDING` from processor outcome `UNKNOWN` |
| `0007_gateway_nonce_claims.sql` | M1 | `gateway_nonce_claims`, keyed by `(payer, nonce)`, for durable seller gateway replay protection |
| `NNNN_gateway_sales.sql` | M1 | `gateway_sales` (seller side) |
| `0008_ledger.sql` | M2 | `accounts`, `journal_entries`, `postings`, deferred balance check and agent account creation trigger |
| `0009_budgets.sql` | M2 | Per-agent budget counters with a backfill and a trigger for new agents |
| `0010_payments.sql` | M2 | Buyer payments and append-only payment events |
| `0011_idempotency.sql` | M2 | Agent-scoped claims, request hash, processing lease, stored JSON response and expiry |
| `0012_payment_runtime.sql` | M2 | Stored authorization preparation and upstream response independent of key retention |
| `0013_policy.sql` | M3 | Per-agent rules, default policy creation, and backfill |
| `0014_policy_reservation_fence.sql` | M3 | Transaction-local writer fence for new approval and reservation transitions |
| `0015_reconciliation.sql` | M3 | Submission block hint, reconciliation scheduling and latest attempt |
| `0016_outbox.sql` | M4 | Transactional outbox and payment state trigger |
| `0017_event_consumers.sql` | M4 | Processed event, audit sink, and dead-letter records |
| `0018_event_projections.sql` | M4 | Durable aggregate snapshot for event-driven statistics |
| `0019_reconciliation_report.sql` | M3 | Daily sandbox reconciliation runs and discrepancies |

Rows after `0003` take the next free number when they merge (the runner refuses gaps and duplicates), in the
order listed.

No migration for the demo (D-51): demo agents are ordinary `agents` rows and demo results are not stored (§2.8).

## 2. Schema

### 2.1 Core tables (M1)

`merchants` and `services` ship in `0002_catalog.sql`; the agent tables follow in their own migration (§1).

```sql
CREATE FUNCTION forbid_mutation() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  RAISE EXCEPTION '% is append-only (D-09)', TG_TABLE_NAME USING ERRCODE = 'restrict_violation';
END $$;

CREATE TABLE agents (
  id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  name       TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 64),
  status     TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','paused')),       -- D-20
  version    INT  NOT NULL DEFAULT 1,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX agents_name_lower ON agents (lower(name));   -- names are unique ignoring case
CREATE INDEX agents_created ON agents (created_at DESC, id DESC);  -- admin list cursor (api-design §1.6)

CREATE TABLE agent_api_keys (
  id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  agent_id   UUID NOT NULL REFERENCES agents(id),
  key_hash   BYTEA NOT NULL UNIQUE CHECK (length(key_hash) = 32),  -- sha256(key); key shown once (D-20)
  prefix     TEXT NOT NULL,                                        -- "apk_test_5J3m" for display
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  revoked_at TIMESTAMPTZ
);

CREATE TABLE wallets (                                -- one testnet EOA per agent (D-21)
  agent_id      UUID PRIMARY KEY REFERENCES agents(id),
  address       TEXT NOT NULL UNIQUE CHECK (address ~ '^0x[0-9a-f]{40}$'),
  encrypted_key BYTEA NOT NULL,                       -- AES-256-GCM ciphertext+tag of the secp256k1 key
  key_nonce     BYTEA NOT NULL CHECK (length(key_nonce) = 12),  -- GCM nonce (not the EIP-3009 nonce)
  key_version   INT  NOT NULL DEFAULT 1,              -- which master key (env) encrypted it
  created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE merchants (                              -- seeded only (§2.2); no admin API (D-24)
  id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  name       TEXT NOT NULL UNIQUE,
  pay_to     TEXT NOT NULL CHECK (pay_to ~ '^0x[0-9a-f]{40}$'),
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE services (                               -- seeded, read-only catalog (D-24)
  id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  merchant_id         UUID NOT NULL REFERENCES merchants(id),
  name                TEXT NOT NULL,
  description         TEXT NOT NULL DEFAULT '',
  method              TEXT NOT NULL CHECK (method IN ('GET','POST')),
  gateway_path        TEXT NOT NULL UNIQUE CHECK (gateway_path ~ '^/[a-z0-9/_-]+$'),
  upstream_url        TEXT NOT NULL,
  price               BIGINT NOT NULL CHECK (price > 0),       -- fixed per call
  network             TEXT NOT NULL DEFAULT 'eip155:84532' CHECK (network = 'eip155:84532'),  -- D-06
  asset               TEXT NOT NULL CHECK (asset ~ '^0x[0-9a-f]{40}$'),
  pay_to              TEXT NOT NULL CHECK (pay_to ~ '^0x[0-9a-f]{40}$'),  -- defaults to merchant's in Go
  max_timeout_seconds INT  NOT NULL DEFAULT 120 CHECK (max_timeout_seconds BETWEEN 10 AND 600),
  created_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX agent_api_keys_agent ON agent_api_keys (agent_id);
CREATE INDEX services_merchant    ON services (merchant_id);
```

The `network` CHECK makes "testnet only" (D-06) a database fact, not just config. `services` has no `status` or
`version` column: nothing edits a service at runtime; a catalog change is a new migration.

### 2.2 Catalog seed, in `0002_catalog.sql` (M1)

```sql
-- D-24: the five demo APIs. Fixed UUIDs so docs, the demo runner and tests can name them.
INSERT INTO merchants (id, name, pay_to) VALUES
  ('0193a0b0-0000-7000-8000-000000000001', 'Demo Data Co',
   '0x9a1b3c00000000000000000000000000000077e0');      -- demo merchant's testnet address (public, not a secret)

INSERT INTO services (id, merchant_id, name, description, method, gateway_path, upstream_url,
                      price, asset, pay_to) VALUES
  ('0193a0b1-1111-7000-8000-000000000001', '0193a0b0-0000-7000-8000-000000000001',
   'Market data API',  'Daily OHLCV for a ticker',     'GET', '/paid/market-data',
   'http://demo-merchant:9001/market-data',      50000, '0x036cbd53842c5426634e7929541ec2318f3dcf7e',
   '0x9a1b3c00000000000000000000000000000077e0'),
  ('0193a0b1-1111-7000-8000-000000000002', '0193a0b0-0000-7000-8000-000000000001',
   'Fundamentals API', 'Income statement and ratios', 'GET', '/paid/fundamentals',
   'http://demo-merchant:9001/fundamentals',    100000, '0x036cbd53842c5426634e7929541ec2318f3dcf7e',
   '0x9a1b3c00000000000000000000000000000077e0'),
  ('0193a0b1-1111-7000-8000-000000000003', '0193a0b0-0000-7000-8000-000000000001',
   'News API',         'Latest headlines for a ticker', 'GET', '/paid/news',
   'http://demo-merchant:9001/news',             20000, '0x036cbd53842c5426634e7929541ec2318f3dcf7e',
   '0x9a1b3c00000000000000000000000000000077e0'),
  ('0193a0b1-1111-7000-8000-000000000004', '0193a0b0-0000-7000-8000-000000000001',
   'Sentiment API',    'Sentiment score from news',     'GET', '/paid/sentiment',
   'http://demo-merchant:9001/sentiment',       150000, '0x036cbd53842c5426634e7929541ec2318f3dcf7e',
   '0x9a1b3c00000000000000000000000000000077e0'),
  ('0193a0b1-1111-7000-8000-000000000005', '0193a0b0-0000-7000-8000-000000000001',
   'Premium report',   'Full research report',          'GET', '/paid/premium-report',
   'http://demo-merchant:9001/premium-report',  800000, '0x036cbd53842c5426634e7929541ec2318f3dcf7e',
   '0x9a1b3c00000000000000000000000000000077e0');
```

| Service | Price (USDC) | Atomic units |
|---------|--------------|--------------|
| Market data | 0.05 | `50000` |
| Fundamentals | 0.10 | `100000` |
| News | 0.02 | `20000` |
| Sentiment | 0.15 | `150000` |
| Premium report | 0.80 | `800000` |

- The upstream host `demo-merchant` resolves in compose and on Kubernetes because the app chart names the
  demo-merchant Service `demo-merchant` (D-44), so one seed works everywhere.
- The `pay_to` value above is a placeholder until M1 picks the demo merchant's real testnet address; it is public
  data, not a secret (D-48). The merchant's revenue account is created by the ledger migration's backfill (§2.5).
- The asset is Base Sepolia USDC, lowercase to satisfy the address `CHECK`.

### 2.3 `NNNN_gateway_sales.sql` (M1, seller side)

```sql
CREATE TABLE gateway_sales (                          -- one row per paid request seen by the gateway (D-05)
  id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  service_id      UUID NOT NULL REFERENCES services(id),
  merchant_id     UUID NOT NULL REFERENCES merchants(id),
  payer           TEXT NOT NULL CHECK (payer ~ '^0x[0-9a-f]{40}$'),
  amount          BIGINT NOT NULL CHECK (amount > 0),
  network         TEXT NOT NULL,
  nonce           BYTEA NOT NULL CHECK (length(nonce) = 32),
  outcome         TEXT NOT NULL CHECK (outcome IN ('verified','settled','verify_failed',
                                                   'upstream_failed','settle_failed')),
  upstream_status INT,
  error_reason    TEXT,                               -- facilitator errorReason, verbatim
  tx_hash         TEXT CHECK (tx_hash ~ '^0x[0-9a-f]{64}$'),
  created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
  settled_at      TIMESTAMPTZ,
  UNIQUE (network, payer, nonce)                      -- refuse a replayed authorization before the facilitator
);
CREATE INDEX gateway_sales_service ON gateway_sales (service_id, created_at DESC);
```

The buyer and seller sides share no tables except the catalog (D-02); the gateway never reads `payments`.

### 2.4 `NNNN_payments.sql` (M2)

```sql
CREATE TABLE payments (
  id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  agent_id        UUID NOT NULL REFERENCES agents(id),
  service_id      UUID NOT NULL REFERENCES services(id),
  idempotency_key TEXT NOT NULL,
  state           TEXT NOT NULL CHECK (state IN ('CREATED','APPROVED','DENIED','RESERVED','SIGNED',
                                                 'SUBMITTED','SETTLED','FAILED','UNKNOWN')),  -- D-13
  decision        TEXT CHECK (decision IN ('allow','deny')),                                  -- D-22
  denial_reason   TEXT,                       -- policy reason code or insufficient_budget
  request         JSONB NOT NULL,             -- {method,path,query,body}: lets a restart resume (D-14)
  amount          BIGINT NOT NULL CHECK (amount > 0),
  network         TEXT NOT NULL,
  asset           TEXT NOT NULL,
  pay_to          TEXT NOT NULL,
  payer           TEXT NOT NULL,              -- agent wallet address
  nonce           BYTEA UNIQUE CHECK (length(nonce) = 32),   -- set once before signing (D-16)
  valid_after     TIMESTAMPTZ,
  valid_before    TIMESTAMPTZ,                -- now + 120 s (D-19)
  signed_payload  JSONB,                      -- the x402 PaymentPayload; every retry resends it (D-16)
  tx_hash         TEXT CHECK (tx_hash ~ '^0x[0-9a-f]{64}$'),
  failure_reason  TEXT,
  version         INT NOT NULL DEFAULT 1,     -- optimistic check on every transition
  created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
  settled_at      TIMESTAMPTZ,
  UNIQUE (agent_id, idempotency_key),         -- second guard behind idempotency_keys (D-15)
  CHECK (state NOT IN ('SIGNED','SUBMITTED','SETTLED','UNKNOWN')
         OR (nonce IS NOT NULL AND signed_payload IS NOT NULL AND valid_before IS NOT NULL))
);
CREATE INDEX payments_created ON payments (created_at DESC, id DESC);
CREATE INDEX payments_agent   ON payments (agent_id, created_at DESC, id DESC);
CREATE INDEX payments_state   ON payments (state, created_at DESC);
CREATE INDEX payments_service ON payments (service_id, created_at DESC);

CREATE TABLE payment_events (                 -- state history (D-13), append-only
  id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  payment_id UUID NOT NULL REFERENCES payments(id),
  from_state TEXT,                            -- NULL for the creating event
  to_state   TEXT NOT NULL,
  event      TEXT NOT NULL,                   -- policy_allow, reserve, settle_ok, ...
  note       TEXT,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX payment_events_payment ON payment_events (payment_id, id);
CREATE TRIGGER payment_events_append_only BEFORE UPDATE OR DELETE ON payment_events
  FOR EACH ROW EXECUTE FUNCTION forbid_mutation();

CREATE TABLE idempotency_keys (               -- D-15
  agent_id        UUID NOT NULL REFERENCES agents(id),
  key             TEXT NOT NULL,              -- admin fund calls are stored as 'admin:' || key
  request_hash    BYTEA NOT NULL CHECK (length(request_hash) = 32),  -- sha256(method+path+body)
  status          TEXT NOT NULL CHECK (status IN ('in_progress','completed')),
  lease_token     UUID,                       -- owner of the in-flight request (system-design.md §4)
  locked_until    TIMESTAMPTZ,                -- lease 60 s; an expired lease may be taken over
  status_code     INT,
  response        JSONB,                      -- exact body replayed on retry
  payment_id      UUID REFERENCES payments(id),
  created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
  expires_at      TIMESTAMPTZ NOT NULL,       -- created_at + 7 days
  PRIMARY KEY (agent_id, key)
);
CREATE INDEX idempotency_keys_expiry ON idempotency_keys (expires_at);
```

`INSERT ... ON CONFLICT (agent_id, key) DO NOTHING RETURNING` claims a key; zero rows means "load it
`FOR UPDATE` and compare the hash" (lease protocol in system-design.md §4). The `CHECK` on `payments` encodes D-16 at the row level: nothing is signed or submitted without a
stored nonce and payload.

### 2.5 Ledger and budgets (M2)

```sql
CREATE TABLE accounts (                       -- D-10
  id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  code        TEXT NOT NULL UNIQUE,           -- 'treasury', 'agent:{uuid}:available', 'merchant:{uuid}:revenue'
  kind        TEXT NOT NULL CHECK (kind IN ('treasury','external','agent_available','agent_reserved',
                                            'agent_spent','merchant_revenue')),
  agent_id    UUID REFERENCES agents(id),
  merchant_id UUID REFERENCES merchants(id),
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  CHECK ((kind LIKE 'agent_%') = (agent_id IS NOT NULL)),
  CHECK ((kind = 'merchant_revenue') = (merchant_id IS NOT NULL))
);

CREATE TABLE journal_entries (
  id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  kind       TEXT NOT NULL CHECK (kind IN ('fund','reserve','settle','release','sale','reversal')),
  payment_id UUID REFERENCES payments(id),    -- NULL for fund and sale
  sale_id    UUID REFERENCES gateway_sales(id),
  reverses   BIGINT REFERENCES journal_entries(id),   -- corrections are reversing entries (D-09)
  memo       TEXT,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX journal_entries_payment ON journal_entries (payment_id) WHERE payment_id IS NOT NULL;

CREATE TABLE postings (
  id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  entry_id   BIGINT NOT NULL REFERENCES journal_entries(id),
  account_id BIGINT NOT NULL REFERENCES accounts(id),
  amount     BIGINT NOT NULL CHECK (amount <> 0),   -- signed: + increases the account, − decreases it
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX postings_entry   ON postings (entry_id);
CREATE INDEX postings_account ON postings (account_id);

-- Every entry sums to zero, checked at COMMIT (D-09). Go checks first; this is the backstop.
CREATE FUNCTION check_entry_balanced() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE total BIGINT; n INT;
BEGIN
  SELECT COALESCE(SUM(amount), 0), COUNT(*) INTO total, n FROM postings WHERE entry_id = NEW.entry_id;
  IF total <> 0 OR n < 2 THEN
    RAISE EXCEPTION 'journal entry % unbalanced: sum=% postings=%', NEW.entry_id, total, n
      USING ERRCODE = 'check_violation';
  END IF;
  RETURN NULL;
END $$;
CREATE CONSTRAINT TRIGGER postings_balanced AFTER INSERT ON postings
  DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION check_entry_balanced();

CREATE TRIGGER journal_entries_append_only BEFORE UPDATE OR DELETE ON journal_entries
  FOR EACH ROW EXECUTE FUNCTION forbid_mutation();
CREATE TRIGGER postings_append_only BEFORE UPDATE OR DELETE ON postings
  FOR EACH ROW EXECUTE FUNCTION forbid_mutation();

CREATE TABLE budgets (                        -- fast-path counters (D-11)
  agent_id     UUID PRIMARY KEY REFERENCES agents(id),
  limit_amount BIGINT NOT NULL DEFAULT 0,     -- total ever funded; "limit" is a reserved word
  reserved     BIGINT NOT NULL DEFAULT 0,
  spent        BIGINT NOT NULL DEFAULT 0,
  updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  CHECK (limit_amount >= 0), CHECK (reserved >= 0), CHECK (spent >= 0),
  CHECK (reserved + spent <= limit_amount)
);

INSERT INTO accounts (code, kind) VALUES ('treasury', 'treasury'), ('chain:inbound', 'external');
INSERT INTO budgets (agent_id) SELECT id FROM agents;                     -- backfill M1 agents
INSERT INTO accounts (code, kind, agent_id)
  SELECT 'agent:' || a.id || ':' || k, 'agent_' || k, a.id
  FROM agents a CROSS JOIN (VALUES ('available'), ('reserved'), ('spent')) v(k);
INSERT INTO accounts (code, kind, merchant_id)                           -- the seeded merchant (§2.2)
  SELECT 'merchant:' || id || ':revenue', 'merchant_revenue', id FROM merchants;
```

- **Budget CHECKs are a second guard.** D-12's conditional `UPDATE` is what prevents overspend; if a code bug
  ever skipped its `WHERE`, `reserved + spent <= limit_amount` still aborts the transaction.
- **Sign convention.** Agent accounts carry positive balances; `treasury` and `chain:inbound` go negative as
  sources. Movements (D-10): fund `treasury −, available +`; reserve `available −, reserved +`; settle
  `reserved −, spent +`; release `reserved −, available +`; seller sale `chain:inbound −, merchant revenue +`.
- A deferred trigger checks new journal headers, including those with zero postings. Postings can only be added in
  the transaction that created the journal. Use a reversal entry to correct a committed journal.
- Agent accounts are created in the same transaction as the agent row; the seeded merchant's revenue account comes
  from the backfill above (merchants are never created at runtime).
- `chain:inbound` (D-10) is the seller side's counter-account for money arriving on chain from outside buyers (the
  two sides share no state, D-02), so a sale posts `chain:inbound −, merchant revenue +`.

### 2.6 Policy and reconciliation (M3)

```sql
CREATE TABLE policies (                       -- policies are data (D-22)
  agent_id   UUID PRIMARY KEY REFERENCES agents(id),
  rules      JSONB NOT NULL DEFAULT '{}',     -- {per_purchase_max, daily_limit}, validated in Go
  version    INT NOT NULL DEFAULT 1,
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
INSERT INTO policies (agent_id) SELECT id FROM agents;
```

Migration `0013_policy.sql` installs the default policy trigger and backfills existing agents. Migration
`0014_policy_reservation_fence.sql` then fences new state transitions into `APPROVED` and `RESERVED`.
Apply both migrations before serving policy-enabled purchases. After an allow
decision, the purchase writer calls `ApproveAndReserve`. That helper sets the transaction-local
`agentpay.policy_approval_payment` to the payment ID in its savepoint. The database trigger requires
that exact ID on both transitions. The helper clears the marker on success, and a savepoint rollback
restores the preceding setting together with the payment, budget, and ledger writes.

Older API instances and workers lack the marker, so they receive SQLSTATE `55000` on a new approval
or reservation after migration. An application rollback leaves the migration in place. Old binaries
can still read payments and finish or release existing holds, including holds that need preparation,
signing, or submission. Any `CREATED` payment from that interval can resume when a policy-aware
worker returns. New reservations require a policy-aware binary throughout the rollback.

```sql
ALTER TABLE payments
  ADD COLUMN submitted_block_hint BIGINT CHECK (submitted_block_hint >= 0),
  ADD COLUMN recon_attempts       INT NOT NULL DEFAULT 0,      -- D-18
  ADD COLUMN recon_last_checked_at TIMESTAMPTZ,
  ADD COLUMN recon_auth_state     BOOLEAN,     -- last authorizationState(payer, nonce) result
  ADD COLUMN recon_last_error     TEXT,
  ADD COLUMN recon_next_check_at  TIMESTAMPTZ;
CREATE INDEX payments_unknown_due
  ON payments (recon_next_check_at NULLS FIRST, updated_at, id)
  WHERE state = 'UNKNOWN';

CREATE TABLE reconciliation_runs (
  id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  kind        TEXT NOT NULL CHECK (kind IN ('unknown_sweep','daily_report')),
  started_at  TIMESTAMPTZ NOT NULL,
  finished_at TIMESTAMPTZ,
  checked     INT NOT NULL DEFAULT 0,
  settled     INT NOT NULL DEFAULT 0,
  failed      INT NOT NULL DEFAULT 0,
  mismatches  INT NOT NULL DEFAULT 0,
  error       TEXT
);
CREATE INDEX reconciliation_runs_started ON reconciliation_runs (kind, started_at DESC);

CREATE TABLE reconciliation_results (
  id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  run_id      UUID NOT NULL REFERENCES reconciliation_runs(id),
  payment_id  UUID REFERENCES payments(id),
  kind        TEXT NOT NULL CHECK (kind IN ('resolved_settled','resolved_failed',
                                            'mismatch_missing_onchain','mismatch_missing_ledger',
                                            'mismatch_amount')),
  ledger_says TEXT, chain_says TEXT,
  delta       BIGINT,                         -- atomic units, signed
  tx_hash     TEXT,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX reconciliation_results_run ON reconciliation_results (run_id);
CREATE INDEX reconciliation_results_mismatch ON reconciliation_results (created_at DESC)
  WHERE kind LIKE 'mismatch_%';
```

Sweep runs that changed nothing are not recorded (one row every 30 s would be noise).

### 2.7 `0016_outbox.sql` (M4)

```sql
CREATE TABLE outbox_events (                  -- inserted in the same tx as the state change (D-25)
  id           UUID PRIMARY KEY,              -- = event id = Nats-Msg-Id; consumers dedupe on it (D-43)
  type         TEXT NOT NULL CHECK (type IN ('payment.settled','payment.failed',
                                             'payment.denied','payment.unknown')),
  payment_id   UUID NOT NULL REFERENCES payments(id),
  payload      JSONB NOT NULL,                -- event body, frozen at write time
  created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  published_at TIMESTAMPTZ,                   -- NULL until JetStream acked the publish (D-25)
  claimed_by   TEXT,                          -- relay instance holding the claim (worker pod name)
  claimed_until TIMESTAMPTZ,                  -- claim lease; an expired claim is re-claimable
  publish_attempts INT NOT NULL DEFAULT 0,
  last_error   TEXT
);
CREATE INDEX outbox_unpublished ON outbox_events (created_at, id) WHERE published_at IS NULL;
```

The payment state trigger inserts the outbox row for each outcome transition. Consumers commit
`processed_events` with their effects. The worker also stores audit events and failures that exhaust delivery.

### 2.8 Demo data (D-51)

Demo results are **not stored**: there is no `demo_runs` table. `POST /v1/admin/demo/scenarios/{name}` computes each
check from the rows the run created (the demo agent's `payments`, `budgets`, postings and `outbox_events`) and returns
the result in the response. Those rows are ordinary data, kept like any other (D-09). A demo agent is an `agents` row
named `demo-<n>` with its own wallet, budget (funded by a normal `fund` entry), policy (`per_tx_max` $0.50,
`daily_limit` $5.00) and accounts; reset pauses the previous one rather than deleting it, because ledger and payment
rows that reference it are append-only (D-51).

## 3. ER diagram

```mermaid
erDiagram
  agents ||--o{ agent_api_keys : authenticates
  agents ||--|| wallets : signs_with
  agents ||--|| budgets : limited_by
  agents ||--|| policies : governed_by
  agents ||--o{ payments : makes
  agents ||--o{ idempotency_keys : sends
  agents ||--o{ accounts : owns
  merchants ||--o{ services : sells
  merchants ||--o{ accounts : earns_into
  services ||--o{ payments : bought_via
  services ||--o{ gateway_sales : sold_as
  payments ||--o{ payment_events : history
  payments ||--o{ journal_entries : posts
  payments ||--o{ outbox_events : emits
  journal_entries ||--|{ postings : contains
  accounts ||--o{ postings : moves
  gateway_sales ||--o{ journal_entries : posts
  reconciliation_runs ||--o{ reconciliation_results : finds
  payments ||--o{ reconciliation_results : checked_in
```

## 4. Key queries

`$n` are pgx parameters. Each block runs inside one `store.WithTx` (D-31). Every payment transition first
loads the row with `SELECT ... FOR UPDATE`, asks the pure `Next(state, event)` (D-13), then writes with
`AND version = $v` so a stale writer updates zero rows and rolls back.

### 4.1 Atomic reserve (D-12)

Runs while the payment is still `CREATED` (see api-design.md §2.2: D-13 has no exit from `APPROVED` for a
failed reservation).

```sql
UPDATE budgets
   SET reserved = reserved + $2, updated_at = $3
 WHERE agent_id = $1
   AND limit_amount - spent - reserved >= $2
RETURNING limit_amount - spent - reserved AS available;
-- 0 rows ⇒ rollback; new tx: CREATED → DENIED (event insufficient_budget) + outbox payment.denied
-- 1 row  ⇒ continue in the same tx:
UPDATE payments SET state = 'RESERVED', decision = 'allow', nonce = $4, valid_after = $5, valid_before = $6,
       version = version + 1, updated_at = $3
 WHERE id = $7 AND state = 'CREATED' AND version = $8;
INSERT INTO journal_entries (kind, payment_id) VALUES ('reserve', $7) RETURNING id;      -- → $e
INSERT INTO postings (entry_id, account_id, amount) VALUES ($e, $available_acct, -$2), ($e, $reserved_acct, $2);
INSERT INTO payment_events (payment_id, from_state, to_state, event) VALUES
  ($7, 'CREATED', 'APPROVED', 'policy_allow'), ($7, 'APPROVED', 'RESERVED', 'reserve');
```

### 4.2 Settle (`SUBMITTED|UNKNOWN → SETTLED`)

```sql
SELECT state, agent_id, amount, version FROM payments WHERE id = $1 FOR UPDATE;
UPDATE payments SET state = 'SETTLED', tx_hash = $2, settled_at = $3, updated_at = $3, version = version + 1
 WHERE id = $1 AND state IN ('SUBMITTED','UNKNOWN') AND version = $4;
UPDATE budgets SET reserved = reserved - $5, spent = spent + $5, updated_at = $3
 WHERE agent_id = $6 AND reserved >= $5;                    -- must hit 1 row, else rollback (bug)
INSERT INTO journal_entries (kind, payment_id) VALUES ('settle', $1) RETURNING id;
INSERT INTO postings (entry_id, account_id, amount) VALUES ($e, $reserved_acct, -$5), ($e, $spent_acct, $5);
INSERT INTO payment_events (payment_id, from_state, to_state, event) VALUES ($1, $old_state, 'SETTLED', 'settle_ok');
-- The payment state trigger inserts the outbox row in this transaction.
```

### 4.3 Release (`→ FAILED`)

Same shape as settle; only the counters and postings differ. Sources: `SUBMITTED` (`settle_rejected`,
upstream failure), `RESERVED|SIGNED` (`abandon`, restart sweep in system-design.md §6.1), and `UNKNOWN` only
when the chain says unused **and** `valid_before` has passed (`chain_expired_unused`, D-18). Never on a guess (D-17).

```sql
UPDATE payments SET state = 'FAILED', failure_reason = $2, updated_at = $3, version = version + 1
 WHERE id = $1 AND state = $old_state AND version = $4;    -- $old_state already checked by Next()
UPDATE budgets SET reserved = reserved - $5, updated_at = $3 WHERE agent_id = $6 AND reserved >= $5;
INSERT INTO postings (entry_id, account_id, amount) VALUES ($e, $reserved_acct, -$5), ($e, $available_acct, $5);
-- + journal_entries('release'), payment_events, outbox_events('payment.failed')
```

### 4.4 Outbox relay (D-25, D-43)

The worker's relay claims rows in a short transaction, publishes **outside** any transaction, then marks them.
A crash between publish and mark re-publishes the same row later; JetStream drops it inside the 2-minute
duplicate window (`Nats-Msg-Id = id`), and consumers dedupe on `event_id` beyond it.

```sql
-- claim (short tx)
UPDATE outbox_events
   SET claimed_by = $worker, claimed_until = $now + interval '30 seconds', publish_attempts = publish_attempts + 1
 WHERE id IN (SELECT id FROM outbox_events
               WHERE published_at IS NULL AND (claimed_until IS NULL OR claimed_until < $now)
               ORDER BY created_at LIMIT 100 FOR UPDATE SKIP LOCKED)
RETURNING id, type, payload;
-- publish each to subject agentpay.events.<type> with header Nats-Msg-Id = id; wait for the JetStream ack
-- mark published (only rows still claimed by us)
UPDATE outbox_events SET published_at = $now, claimed_by = NULL, claimed_until = NULL
 WHERE id = ANY ($acked_ids) AND claimed_by = $worker AND published_at IS NULL;
-- publish failed (NATS down): keep NULL, record the error; the claim lease expires and the row is retried
UPDATE outbox_events SET claimed_until = NULL, last_error = $err WHERE id = ANY ($failed_ids) AND claimed_by = $worker;
```

### 4.5 `UNKNOWN` payments due for the reconciler (D-18)

One reconciler goroutine, so no lock is needed; the resolving transition uses the version check.

```sql
SELECT id, agent_id, payer, nonce, valid_before, amount, version
  FROM payments
 WHERE state = 'UNKNOWN' AND (recon_next_check_at IS NULL OR recon_next_check_at <= $now)
 ORDER BY recon_next_check_at NULLS FIRST LIMIT 50;           -- uses payments_unknown_due
```

### 4.6 Ledger balance per account

```sql
SELECT a.code, a.kind, COALESCE(SUM(p.amount), 0) AS balance
  FROM accounts a LEFT JOIN postings p ON p.account_id = a.id
 GROUP BY a.id ORDER BY a.code;
SELECT COALESCE(SUM(amount), 0) FROM postings;                -- whole ledger: must be 0
```

No cached balances: at sandbox volume a `postings_account` index scan is cheap, and a cache would be one more
thing that can disagree.

### 4.7 Budget-vs-ledger audit (INV-2, D-11)

Run by `make audit`, the invariant test and the daily report. **Zero rows = healthy.**

```sql
WITH bal AS (
  SELECT a.agent_id,
         COALESCE(SUM(p.amount) FILTER (WHERE a.kind = 'agent_available'), 0) AS available,
         COALESCE(SUM(p.amount) FILTER (WHERE a.kind = 'agent_reserved'),  0) AS reserved,
         COALESCE(SUM(p.amount) FILTER (WHERE a.kind = 'agent_spent'),     0) AS spent
    FROM accounts a LEFT JOIN postings p ON p.account_id = a.id
   WHERE a.agent_id IS NOT NULL
   GROUP BY a.agent_id)
SELECT b.agent_id, b.limit_amount, b.reserved, b.spent,
       bal.available AS ledger_available, bal.reserved AS ledger_reserved, bal.spent AS ledger_spent
  FROM budgets b JOIN bal USING (agent_id)
 WHERE bal.reserved  <> b.reserved
    OR bal.spent     <> b.spent
    OR bal.available <> b.limit_amount - b.reserved - b.spent;

-- companion checks (also zero rows expected)
SELECT entry_id FROM postings GROUP BY entry_id HAVING SUM(amount) <> 0 OR COUNT(*) < 2;
SELECT p.agent_id, SUM(p.amount) - b.reserved AS drift FROM payments p JOIN budgets b USING (agent_id)
 WHERE p.state IN ('RESERVED','SIGNED','SUBMITTED','UNKNOWN') GROUP BY p.agent_id, b.reserved
HAVING SUM(p.amount) <> b.reserved;
```

### 4.8 Daily usage for the policy engine (D-22)

```sql
SELECT COALESCE(SUM(amount), 0) FROM payments
 WHERE agent_id = $1 AND created_at >= $utc_day_start
   AND state IN ('RESERVED','SIGNED','SUBMITTED','UNKNOWN','SETTLED');   -- uses payments_agent
```

## 5. Index justification

| Index | Query it serves |
|-------|-----------------|
| `agent_api_keys.key_hash` UNIQUE | Auth on every agent request (D-20) |
| `services.gateway_path` UNIQUE | Gateway route lookup per request |
| `payments_agent` | `GET /v1/purchases`, admin filter by agent, daily usage §4.8 |
| `payments_created` | Admin payment list, newest first, cursor `(created_at, id)` |
| `payments_state`, `payments_service` | Dashboard filters by state / service, stats overview counts |
| `payments.nonce` UNIQUE, `(agent_id, idempotency_key)` UNIQUE | D-16 / D-15 backstops |
| `payments_unknown_due` (partial) | Reconciler §4.5 and the demo's settlement-timeout wait. Tiny because few rows match |
| `payment_events_payment` | Payment detail timeline |
| `postings_entry`, `postings_account` | Balance trigger; balances §4.6 and audit §4.7 |
| `journal_entries_payment` | Payment detail ledger tab |
| `idempotency_keys_expiry` | Hourly purge |
| `outbox_unpublished` (partial) | Relay poll stays O(pending), not O(history) |
| `gateway_sales (network, payer, nonce)` UNIQUE | Seller-side replay refusal |

## 6. Retention

| Data | Kept | How |
|------|------|-----|
| `payments`, `payment_events`, `journal_entries`, `postings`, `gateway_sales` | Forever | Append-only financial record; never deleted (D-09) |
| `idempotency_keys` | 7 days (D-15) | Hourly `DELETE ... WHERE expires_at < now()`; a non-terminal (`UNKNOWN`) payment's key is skipped until resolved (D-17) |
| `outbox_events` (published) | 30 days | Daily delete |
| `reconciliation_runs/results` | 90 days | Daily delete; mismatches are also logged |
| `agent_api_keys` (revoked) | Forever | Audit trail; rows are tiny |

The append-only triggers make "forever" enforceable; a sandbox reset is `make db-reset`, which drops the
database rather than deleting rows.
