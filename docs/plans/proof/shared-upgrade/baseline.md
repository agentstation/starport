# SU0 baseline: fail-before evidence

Task SU0 of the shared-upgrade plan. Baseline: `origin/main` at `2d3b5d77`.
These two results are the fail-before evidence for SU3, SU5, and SU10.

The environment, the binaries, and the v1.2.1 seed are the same as in
[census.md](census.md#test-environment). Both steps use database `su0`
(`CREATE DATABASE su0 TEMPLATE probe1_src`), which holds the v1.2.1 schema
with migrations 0001–0007 and the v1.2.1 seed rows. Valkey database 5 holds
a copy of the 13 v1.2.1 keys. Object prefix `su0` holds the v1.2.1 seed
object.

The current binary reads the same environment as v1.2.1 for these stores
(`STARPORT_STORAGE_SQL_MODE=postgres`,
`STARPORT_STORAGE_SQL_POSTGRES_URL=postgres://postgres@127.0.0.1:55431/su0?sslmode=disable`,
`STARPORT_STORAGE_MODE=valkey`,
`STARPORT_STORAGE_VALKEY_URL=redis://127.0.0.1:56391/5`,
`STARPORT_FILES_BACKEND=objectstore`, prefix `su0`).

## Step 2: `backup close` refuses a v1.2.1 schema

```text
$ psql -d su0 -c 'select count(*), max(name) from schema_migrations'
7|0007_audit_request_id.sql

$ starport-cur backup close --json
read catalog recovery record: ERROR: relation "catalog_recovery" does not exist (SQLSTATE 42P01)
exit 1

$ psql -d su0 -c 'select count(*), max(name) from schema_migrations'
7|0007_audit_request_id.sql
```

`backup close` does not migrate. It refuses because table
`catalog_recovery` (migration 0009) does not exist. It makes no change.

## Step 3: a current gateway grows the schema to 0015, then refuses

```text
$ timeout 60 starport-cur serve
{"message":"connected to valkey"}
{"message":"relational storage ready"}
create application: read shared configuration: shared configuration is not initialized. Run starport config init --shared
exit 1

$ psql -d su0 -c 'select count(*), max(name) from schema_migrations'
15|0015_directory_user_keys.sql
```

The gateway applies 0008–0015 before it refuses. The refused start also
leaves these changes:

| Store | State after the refused start |
|---|---|
| `team_budget_origins` | 1 row (the 0011 backfill for `team-alpha`) |
| `audit_log` | the 5 v1.2.1 rows now have `seq` 1–5 and `chain_version` 1 |
| `audit_chain_head` | 1 row: `seq` 5, `adopted` 1 |
| `audit_chain_anchors` | 1 row: `seq` 0, reason `adopt`, `row_count` 5 |
| `catalog_recovery` | no row |
| `deployment_configuration_head` | no row |
| Valkey database 5 | 13 keys, no `{starport:` key |
| Object prefix `su0` | the v1.2.1 object only, no `.starport/layout` |

So one refused start of a current gateway on a v1.2.1 deployment changes
the schema and adopts the audit chain. No refusal prevents these writes.
