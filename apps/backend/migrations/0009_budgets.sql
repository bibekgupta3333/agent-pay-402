-- 0009_budgets: per-agent budget counters in atomic USDC units (D-11, D-12).
CREATE TABLE budgets (
  agent_id     UUID PRIMARY KEY REFERENCES agents(id),
  limit_amount BIGINT NOT NULL DEFAULT 0,
  reserved     BIGINT NOT NULL DEFAULT 0,
  spent        BIGINT NOT NULL DEFAULT 0,
  updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT budgets_limit_nonnegative CHECK (limit_amount >= 0),
  CONSTRAINT budgets_reserved_nonnegative CHECK (reserved >= 0),
  CONSTRAINT budgets_spent_nonnegative CHECK (spent >= 0),
  -- Widen the sum so even BIGINT inputs whose sum overflows fail this check.
  CONSTRAINT budgets_within_limit CHECK (reserved::numeric + spent <= limit_amount)
);

CREATE FUNCTION create_agent_budget() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  EXECUTE format('INSERT INTO %I.budgets (agent_id) VALUES ($1)', TG_TABLE_SCHEMA) USING NEW.id;
  RETURN NULL;
END $$;

-- Initialize new agents in their INSERT transaction so D-12 can update an existing row.
-- Install the trigger before backfilling to block concurrent agent inserts until commit.
CREATE TRIGGER agents_create_budget AFTER INSERT ON agents
  FOR EACH ROW EXECUTE FUNCTION create_agent_budget();

INSERT INTO budgets (agent_id) SELECT id FROM agents;
