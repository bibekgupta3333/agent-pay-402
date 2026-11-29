-- PENDING is reserved for the durable in-flight request. UNKNOWN means processing returned
-- without proof of settlement, so retries must replay 202 instead of calling the processor again.
ALTER TABLE purchase_requests
  DROP CONSTRAINT purchase_requests_state_check,
  ADD CONSTRAINT purchase_requests_state_check CHECK (state IN ('PENDING', 'UNKNOWN', 'SETTLED'));
