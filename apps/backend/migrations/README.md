# migrations

Numbered `NNNN_name.sql` files, embedded into `agentpayd` and applied in order by our own runner (D-29).

- Versions are contiguous from `0001`; a gap or duplicate fails startup.
- Never edit or rename a file once applied; add a new one (an edited file is refused by checksum).
- **Every file runs inside one transaction**, together with its `schema_migrations` row. Statements that cannot
  run in a transaction (`CREATE INDEX CONCURRENTLY`, `VACUUM`, `CREATE DATABASE`) are not supported; a failed file
  leaves nothing behind.

## Expand and contract (D-44)

The migration job runs before the new pods roll out. Keep the schema compatible with the previous release
while its pods are serving and while that release is the rollback target. The binary's readiness check
accepts an applied schema version greater than or equal to the latest migration it embeds. A rollback
leaves the schema in place.

1. **Expand.** Add the new column while retaining the old one. Backfill existing rows and keep writes
   compatible with both versions during the rollout.
2. **Switch.** Ship code that stops reading and writing the old column. Keep the old column throughout
   this release.
3. **Contract.** Drop the old column in a later release, once the previous release and rollback target
   can run without it. To rename a column, add the replacement during expansion and remove the original
   during contraction.

The PR check runs `python3 .github/scripts/check-migrations.py` from the repository root. It flags direct
`ALTER TABLE` column drops and renames in forward SQL, including forms that omit `COLUMN`. Review all
migration SQL for compatibility, including SQL inside function bodies or generated dynamically. When
a contract migration is ready, review a file-specific change to the check alongside that migration and
record which release stopped using the column.
