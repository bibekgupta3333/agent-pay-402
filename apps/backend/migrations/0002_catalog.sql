-- 0002_catalog: the seeded, read-only service catalog (D-24, docs/data-model.md §2.1-§2.2).
-- merchants and services are created and seeded together: nothing writes them at runtime,
-- so a catalog change is always a new migration (D-44 expand/contract).

CREATE TABLE merchants (                              -- seeded only; no admin API (D-24)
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
  price               BIGINT NOT NULL CHECK (price > 0),       -- D-08 atomic USDC units, fixed per call
  network             TEXT NOT NULL DEFAULT 'eip155:84532' CHECK (network = 'eip155:84532'),  -- D-06
  asset               TEXT NOT NULL CHECK (asset ~ '^0x[0-9a-f]{40}$'),
  pay_to              TEXT NOT NULL CHECK (pay_to ~ '^0x[0-9a-f]{40}$'),
  max_timeout_seconds INT  NOT NULL DEFAULT 120 CHECK (max_timeout_seconds BETWEEN 10 AND 600),
  created_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX services_merchant ON services (merchant_id);

-- D-24: the five demo APIs. Fixed UUIDs so docs, the demo runner and tests can name them.
-- PLACEHOLDER pay_to: not a real wallet. It is replaced (by a new migration) once the demo merchant's
-- Base Sepolia testnet address is chosen; it is public data, not a secret (D-48).
INSERT INTO merchants (id, name, pay_to) VALUES
  ('0193a0b0-0000-7000-8000-000000000001', 'Demo Data Co',
   '0x9a1b3c00000000000000000000000000000077e0');

-- upstream_url uses the host `demo-merchant`, the compose service and the Kubernetes Service name
-- (D-44), so one seed works in every environment. asset is Base Sepolia USDC
-- (0x036CbD53842c5426634e7929541eC2318f3dCF7e), lowercased for the address CHECK.
INSERT INTO services (id, merchant_id, name, description, method, gateway_path, upstream_url,
                      price, asset, pay_to) VALUES
  ('0193a0b1-1111-7000-8000-000000000001', '0193a0b0-0000-7000-8000-000000000001',
   'Market data API',  'Daily OHLCV for a ticker',      'GET', '/paid/market-data',
   'http://demo-merchant:9001/market-data',      50000, '0x036cbd53842c5426634e7929541ec2318f3dcf7e',
   '0x9a1b3c00000000000000000000000000000077e0'),
  ('0193a0b1-1111-7000-8000-000000000002', '0193a0b0-0000-7000-8000-000000000001',
   'Fundamentals API', 'Income statement and ratios',   'GET', '/paid/fundamentals',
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
