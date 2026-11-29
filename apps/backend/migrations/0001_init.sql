-- 0001_init: baseline. Domain tables arrive in later migrations (docs/data-model.md).
-- pgcrypto provides gen_random_uuid() and digest() for the schema that follows.
CREATE EXTENSION IF NOT EXISTS pgcrypto;
