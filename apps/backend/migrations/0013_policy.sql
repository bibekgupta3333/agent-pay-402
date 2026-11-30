-- 0013_policy: one versioned spending policy per agent (D-22).
CREATE TABLE policies (
  agent_id   UUID PRIMARY KEY REFERENCES agents(id),
  rules      JSONB NOT NULL DEFAULT '{}',
  version    INT NOT NULL DEFAULT 1 CHECK (version > 0),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT policies_rules_object CHECK (jsonb_typeof(rules) = 'object')
);

CREATE FUNCTION create_agent_policy() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  EXECUTE format('INSERT INTO %I.policies (agent_id, updated_at) VALUES ($1, $2)', TG_TABLE_SCHEMA)
    USING NEW.id, NEW.created_at;
  RETURN NULL;
END $$;

-- The trigger installation blocks concurrent agent writes until backfill commits.
CREATE TRIGGER agents_create_policy AFTER INSERT ON agents
  FOR EACH ROW EXECUTE FUNCTION create_agent_policy();

INSERT INTO policies (agent_id) SELECT id FROM agents;
