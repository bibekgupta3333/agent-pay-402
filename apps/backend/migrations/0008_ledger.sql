-- 0008_ledger: append-only double-entry journal (D-09, D-10).
CREATE TABLE accounts (
  id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  code        TEXT NOT NULL UNIQUE,
  kind        TEXT NOT NULL CHECK (kind IN ('treasury', 'external', 'agent_available',
                                            'agent_reserved', 'agent_spent', 'merchant_revenue')),
  agent_id    UUID REFERENCES agents(id),
  merchant_id UUID REFERENCES merchants(id),
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  CHECK ((kind IN ('agent_available', 'agent_reserved', 'agent_spent')) = (agent_id IS NOT NULL)),
  CHECK ((kind = 'merchant_revenue') = (merchant_id IS NOT NULL))
);

CREATE TABLE journal_entries (
  id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  kind       TEXT NOT NULL CHECK (kind IN ('fund', 'reserve', 'settle', 'release', 'sale', 'reversal')),
  -- The payment and gateway sale tables arrive in later migrations.
  payment_id UUID,
  sale_id    UUID,
  reverses   BIGINT REFERENCES journal_entries(id),
  memo       TEXT,
  created_xid XID8 NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX journal_entries_payment ON journal_entries (payment_id) WHERE payment_id IS NOT NULL;

CREATE TABLE postings (
  id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  entry_id   BIGINT NOT NULL REFERENCES journal_entries(id),
  account_id BIGINT NOT NULL REFERENCES accounts(id),
  amount     BIGINT NOT NULL CHECK (amount <> 0),
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX postings_entry ON postings (entry_id);
CREATE INDEX postings_account ON postings (account_id);

CREATE TRIGGER journal_entries_append_only BEFORE UPDATE OR DELETE ON journal_entries
  FOR EACH ROW EXECUTE FUNCTION forbid_mutation();
CREATE TRIGGER postings_append_only BEFORE UPDATE OR DELETE ON postings
  FOR EACH ROW EXECUTE FUNCTION forbid_mutation();
CREATE TRIGGER journal_entries_no_truncate BEFORE TRUNCATE ON journal_entries
  FOR EACH STATEMENT EXECUTE FUNCTION forbid_mutation();
CREATE TRIGGER postings_no_truncate BEFORE TRUNCATE ON postings
  FOR EACH STATEMENT EXECUTE FUNCTION forbid_mutation();

-- Stamp the top-level transaction even when the caller supplies a value or uses a savepoint.
CREATE FUNCTION stamp_journal_entry_xid() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  NEW.created_xid := pg_current_xact_id();
  RETURN NEW;
END $$;

CREATE TRIGGER journal_entries_stamp_xid BEFORE INSERT ON journal_entries
  FOR EACH ROW EXECUTE FUNCTION stamp_journal_entry_xid();

-- VOLATILE lets the lookup see a header inserted by a writing CTE in the same statement.
CREATE FUNCTION check_posting_entry_xid() RETURNS trigger LANGUAGE plpgsql VOLATILE AS $$
DECLARE
  entry_xid XID8;
BEGIN
  EXECUTE format('SELECT created_xid FROM %I.journal_entries WHERE id = $1', TG_TABLE_SCHEMA)
    INTO entry_xid USING NEW.entry_id;
  IF entry_xid IS DISTINCT FROM pg_current_xact_id() THEN
    RAISE EXCEPTION 'cannot append posting to journal entry % outside its creation transaction', NEW.entry_id
      USING ERRCODE = 'restrict_violation', CONSTRAINT = 'postings_creation_transaction';
  END IF;
  RETURN NEW;
END $$;

CREATE TRIGGER postings_creation_transaction BEFORE INSERT ON postings
  FOR EACH ROW EXECUTE FUNCTION check_posting_entry_xid();

CREATE FUNCTION check_entry_balanced() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
  journal_id BIGINT;
  total NUMERIC;
  posting_count BIGINT;
BEGIN
  IF TG_TABLE_NAME = 'journal_entries' THEN
    journal_id := NEW.id;
  ELSE
    journal_id := NEW.entry_id;
  END IF;
  EXECUTE format('SELECT COALESCE(SUM(amount), 0), COUNT(*) FROM %I.postings WHERE entry_id = $1', TG_TABLE_SCHEMA)
    INTO total, posting_count USING journal_id;
  IF total <> 0 OR posting_count < 2 THEN
    RAISE EXCEPTION 'journal entry % unbalanced: sum=% postings=%', journal_id, total, posting_count
      USING ERRCODE = 'check_violation', CONSTRAINT = 'postings_balanced';
  END IF;
  RETURN NULL;
END $$;

-- A header event covers entries with no legs. Posting events also cover legs added
-- after an early SET CONSTRAINTS ... IMMEDIATE drained the header event.
CREATE CONSTRAINT TRIGGER postings_balanced AFTER INSERT ON journal_entries
  DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION check_entry_balanced();
CREATE CONSTRAINT TRIGGER postings_balanced AFTER INSERT ON postings
  DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION check_entry_balanced();

INSERT INTO accounts (code, kind) VALUES ('treasury', 'treasury'), ('chain:inbound', 'external');

INSERT INTO accounts (code, kind, merchant_id)
  SELECT 'merchant:' || id || ':revenue', 'merchant_revenue', id FROM merchants;

-- D-10: the accounts and their agent commit together.
CREATE FUNCTION create_agent_ledger_accounts() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  EXECUTE format(
    'INSERT INTO %I.accounts (code, kind, agent_id)
       SELECT ''agent:'' || $1 || '':'' || leg, ''agent_'' || leg, $1
       FROM (VALUES (''available''), (''reserved''), (''spent'')) AS legs(leg)',
    TG_TABLE_SCHEMA
  ) USING NEW.id;
  RETURN NEW;
END $$;

CREATE TRIGGER agents_create_ledger_accounts AFTER INSERT ON agents
  FOR EACH ROW EXECUTE FUNCTION create_agent_ledger_accounts();

-- Install the trigger first so concurrent agent inserts cannot slip past the backfill.
INSERT INTO accounts (code, kind, agent_id)
  SELECT 'agent:' || a.id || ':' || v.kind, 'agent_' || v.kind, a.id
  FROM agents a CROSS JOIN (VALUES ('available'), ('reserved'), ('spent')) v(kind);
