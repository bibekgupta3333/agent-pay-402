-- 0014_policy_reservation_fence: new holds require a policy-aware writer.
-- M2 binaries can still drain existing holds after upgrade or an application
-- rollback, but their reservation writes lack the policy-aware transaction marker.
CREATE FUNCTION require_policy_aware_reservation() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF current_setting('agentpay.policy_approval_payment', true) IS DISTINCT FROM NEW.id::text THEN
    RAISE EXCEPTION 'new payment reservations require a policy-aware writer'
      USING ERRCODE = 'object_not_in_prerequisite_state',
            CONSTRAINT = 'payments_require_policy_aware_reservation';
  END IF;
  RETURN NEW;
END $$;

CREATE TRIGGER payments_require_policy_aware_reservation BEFORE UPDATE OF state ON payments
  FOR EACH ROW
  WHEN (OLD.state IS DISTINCT FROM NEW.state AND NEW.state IN ('APPROVED', 'RESERVED'))
  EXECUTE FUNCTION require_policy_aware_reservation();
