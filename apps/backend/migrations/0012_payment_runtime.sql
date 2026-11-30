-- Keep the upstream result with the payment after its idempotency claim expires.
ALTER TABLE payments ADD COLUMN upstream_response JSON;

-- A recovered RESERVED payment must sign the same immutable prepared authorization.
ALTER TABLE payments ADD COLUMN authorization_preparation JSONB;

-- M1 binaries cannot claim a key in the M2 table. Freeze legacy inserts at
-- cutover so mixed replicas or an old binary cannot start a second payment.
CREATE FUNCTION reject_legacy_purchase_insert() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  RAISE EXCEPTION 'legacy purchase writes are closed after financial runtime migration'
    USING ERRCODE = 'object_not_in_prerequisite_state';
END $$;

CREATE TRIGGER purchase_requests_read_only BEFORE INSERT ON purchase_requests
  FOR EACH ROW EXECUTE FUNCTION reject_legacy_purchase_insert();
