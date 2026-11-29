# migrations

Numbered `NNNN_name.sql` files, embedded into `agentpayd` and applied in order by our own runner (D-29).

- Versions are contiguous from `0001`; a gap or duplicate fails startup.
- Never edit or rename a file once applied; add a new one (an edited file is refused by checksum).
- Migrations are expand/contract (D-44): never drop or rename what the previous release reads.
- **Every file runs inside one transaction**, together with its `schema_migrations` row. Statements that cannot
  run in a transaction (`CREATE INDEX CONCURRENTLY`, `VACUUM`, `CREATE DATABASE`) are not supported; a failed file
  leaves nothing behind.
