-- Daily reconciliation report candidate. Assign a migration number after the M4 migrations land.
CREATE TABLE reconciliation_runs (
  id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  kind            TEXT NOT NULL CHECK (kind = 'daily_report'),
  report_day      DATE NOT NULL,
  confirmed_block BIGINT NOT NULL CHECK (confirmed_block >= 0),
  from_block      BIGINT NOT NULL CHECK (from_block >= 0),
  until_block     BIGINT NOT NULL CHECK (until_block >= from_block AND until_block <= confirmed_block),
  totals          JSONB NOT NULL CHECK (jsonb_typeof(totals) = 'array'),
  mismatches      INT NOT NULL CHECK (mismatches >= 0),
  created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX reconciliation_runs_by_day ON reconciliation_runs (report_day, created_at DESC);

CREATE TABLE reconciliation_results (
  id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  run_id     UUID NOT NULL REFERENCES reconciliation_runs(id) ON DELETE CASCADE,
  payment_id UUID REFERENCES payments(id),
  kind       TEXT NOT NULL CHECK (kind IN ('mismatch_missing_onchain', 'mismatch_missing_ledger',
                                          'mismatch_amount', 'mismatch_pay_to', 'mismatch_tx_hash')),
  details    JSONB NOT NULL CHECK (jsonb_typeof(details) = 'object')
);
CREATE INDEX reconciliation_results_by_run ON reconciliation_results (run_id);

CREATE INDEX payments_daily_settled ON payments (settled_at, id) WHERE state = 'SETTLED';
