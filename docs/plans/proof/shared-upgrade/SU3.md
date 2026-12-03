# SU3 proof: SQL source fingerprint and schema step

Task SU3 of the shared-upgrade plan (`docs/plans/shared-upgrade-plan.html`,
branch `codex/upgrade-design`). Baseline `2d3b5d77`. Branch
`codex/su3-sql-source`.

## Change

- `internal/sqlstore/upgrade_source.go` (new):
  - `ErrUpgradeSourceUnknown`: the refusal sentinel. A refusal changes
    nothing.
  - `UpgradeV12Migrations` and `UpgradeRolledBackMigrations`: pinned literal
    lists (0001–0007 and 0001–0015). They are historical facts, so they do not
    follow the embedded set when it grows.
  - `ReadUpgradeSource`: one read-only transaction. It returns whether
    `schema_migrations` exists, the applied names in name order, whether
    `catalog_recovery` exists, the row count of the whole table, and, when
    exactly one row exists, its deployment ID, epoch, and gate state.
  - `UpgradeSchema`: it checks the applied history, then calls the existing
    `Migrate`. It never runs the audit chain `Prepare`.
- `internal/sqlstore/upgrade_source_test.go` (new, package `sqlstore`):
  tests and three exported test hooks (`UpgradeTestConfigs`,
  `MigrateUpgradeTestHistory`, `InsertUpgradeTestAuditRecords`). The hooks
  exist only in the test build. `MigrateUpgradeTestHistory` applies an exact
  list of embedded files through the existing `db.migrate` with an
  `fstest.MapFS`, as `audit_chain_migration_test.go` does. No production
  option applies a partial set, and no SQL file is copied.
- `internal/sqlstore/upgrade_source_startup_test.go` (new, package
  `sqlstore_test`): the fail-before evidence. It needs `internal/audit`, which
  imports `sqlstore`, so it must be an external test package. The
  architecture test reads only non-test imports, so the leaf rule for
  `internal/sqlstore` still holds.

## Decisions

### Recovery row: epoch and state are returned

`ReadUpgradeSource` returns the epoch and the gate state, not only presence.
`internal/sqlstore/recovery_startup.go` already reads `epoch` and `gate_open`
from `catalog_recovery` without an `internal/recovery` import, so this adds no
dependency. It reads only `deployment_id`, `epoch`, and `gate_open`, because
`bootstrap_allowed` does not exist on a schema that stopped between 0009 and
0010. It counts every row of the table: the fingerprint says "no row in it",
so a row of another deployment must not read as absent. With more than one
row, `Recovery` is nil and the caller sees only the count. It reads no
evidence and grants no authority.

### Accepted histories: the brief says "exact", the step accepts interim prefixes

The brief says that `UpgradeSchema` requires the exact v1.2 set or the exact
rolled-back set. `Migrate` commits each file with its own record on
PostgreSQL and SQLite. A process exit during the step can therefore leave
0001–000k with 7 < k < 15. An exact-only check refuses that rerun and breaks
the invariant "Each step is idempotent. A process exit at any point and a
rerun with the same operation ID reaches the same end state."

`UpgradeSchema` therefore accepts an applied history only when it is an
ordered prefix of the embedded set that starts with the whole v1.2 history.
With the current 15 files, this is exactly:

- the v1.2 history (0001–0007);
- each interim history that an interrupted call leaves (0001–0008 through
  0001–0014);
- the rolled-back history (0001–0015), which is also the end state, so a
  second call is a no-op.

It refuses, before any change, with `ErrUpgradeSourceUnknown`: no
`schema_migrations` table, an empty history, the v1.1 history (0001–0005), a
history with a gap, a history with an unknown name, and a history that lacks
0001. The runner (SU2) still owns the other fingerprint items and the
journal comparison on resume.

## Fail-before

The task block names SU0 step 2, which runs in another lane. This lane
records its own evidence.

1. The current startup sequence changes a v1.2 schema. The test applies
   0001–0007, writes two audit records with the 0007 columns, then runs
   `Migrate` and `audit.Open(db, 0).Prepare` (the sequence of
   `internal/app/app.go` `openSQLStore`). After it, the history is no longer
   the v1.2 history, and no `audit_log` row has `seq = 0`.

   ```
   TEST_POSTGRES_URL=postgres://postgres@127.0.0.1:55433/starport_test?sslmode=disable \
     go test -count=1 -timeout 90s -v ./internal/sqlstore -run TestUpgradeSourceStartupPathChangesV12Schema
   --- PASS: TestUpgradeSourceStartupPathChangesV12Schema (0.21s)
       --- PASS: TestUpgradeSourceStartupPathChangesV12Schema/sqlite (0.02s)
       --- PASS: TestUpgradeSourceStartupPathChangesV12Schema/postgres (0.18s)
   exit 0
   ```

   The test passes because it asserts the defect: startup chains every
   pre-chain record. `TestUpgradeSchemaFromV12KeepsAuditRecordsUnchained`
   asserts the opposite for `UpgradeSchema` on the same input.

2. At baseline, no code reads the source set or upgrades the schema. With
   `upgrade_source.go` removed, the SU3 tests do not build:

   ```
   go test -count=1 -timeout 90s ./internal/sqlstore -run Upgrade
   internal/sqlstore/upgrade_source_test.go:82:17: undefined: UpgradeV12Migrations
   FAIL github.com/agentstation/starport/internal/sqlstore [build failed]
   exit 1
   ```

3. Mutation checks (each reverted, file verified with `cmp`):
   - The history check removed from `UpgradeSchema`:
     `TestUpgradeSchemaRefusesUnknownHistoryWithoutChange` fails on sqlite
     and postgres ("Expected error ... but got nil"), exit 1.
   - The `Migrate` call removed from `UpgradeSchema`:
     `TestUpgradeSchemaFromV12KeepsAuditRecordsUnchained` fails on sqlite and
     postgres, exit 1.

## Acceptance

| Criterion | Status | Evidence |
|---|---|---|
| On PostgreSQL with 0001–0007 applied, `ReadUpgradeSource` returns the v1.2 set | met | `TestReadUpgradeSourceOnV12Schema/postgres`: the whole result equals `{SchemaHistory: true, Migrations: v1.2}`, and `schema_migrations` rows are unchanged |
| `UpgradeSchema` reaches 0015 | met | `TestUpgradeSchemaFromV12KeepsAuditRecordsUnchained/postgres`: history equals the embedded set, its first 15 names equal the rolled-back list, and `CheckSchemaCurrent` passes |
| A second call changes nothing | met | same test: the `schema_migrations` rows, with `applied_at`, are equal before and after the second call, and the audit rows stay unchained |
| All `audit_log.seq` values stay 0 | met | same test: 2 rows before and after, both with `seq = 0`, `prev_hash = ''`, and `hash = ''`; `audit_chain_head` and `audit_chain_anchors` are empty |
| `ReadUpgradeSource` is read-only | met | `TestReadUpgradeSourceOnEmptySchemaCreatesNothing`: after the call, neither `schema_migrations` nor `catalog_recovery` exists |
| `UpgradeSchema` refuses an unknown history without change | met | `TestUpgradeSchemaRefusesUnknownHistoryWithoutChange`: five cases, `ErrUpgradeSourceUnknown`, the source and the `schema_migrations` rows are equal before and after |

Other tests: `TestUpgradeSourceHistoriesArePrefixesOfEveryDialect` (both
lists are prefixes of the sqlite, postgres, and mysql directories, and the
exported lists are copies), `TestReadUpgradeSourceReadsRecoveryBoundary`
(no row, a closed epoch-1 row, an open epoch-2 row, two rows),
`TestReadUpgradeSourceReadsInterruptedRecoverySchema` (0001–0009, where
`bootstrap_allowed` is absent), `TestUpgradeSchemaResumesInterruptedHistory`
(8, 10, 14, and 15 applied).

## Verification

PostgreSQL: image
`ghcr.io/agentstation/fixtures/postgres@sha256:f1c3376c26f2609ab9f29f71f824103fe2fcd8ee0346485cb6122a4f93df6f94`
(the `ci.yml` service image), on 127.0.0.1:55433 only, container label
project `su-su3-sql-source`. MySQL was not configured, so the MySQL
contract subtests did not run (UNVERIFIED for MySQL). The plan excludes MySQL
as a source, but the CI job "Verify durable work and complete backup
storage" runs `./internal/sqlstore` with `TEST_MYSQL_DSN`, so these tests
run on MySQL there first. The lane brief gives no MySQL port.

All commands ran with `GOTOOLCHAIN=go1.27.4 GOWORK=off`.

| Command | Result |
|---|---|
| `TEST_POSTGRES_URL=… go test -count=1 -timeout 5m -v ./internal/sqlstore -run Upgrade` | pass, exit 0: 9 tests, 16 subtests (8 sqlite, 8 postgres), 25 PASS lines |
| `TEST_POSTGRES_URL=… go test -count=1 -timeout 8m ./internal/sqlstore ./internal/architecture ./internal/audit` | pass, exit 0 |
| `TEST_POSTGRES_URL=… go test -count=1 -timeout 8m -json ./internal/sqlstore` | pass, exit 0: 272 pass, 0 fail, 12 skip (all skips are existing MySQL-only tests) |
| `go vet ./internal/sqlstore` | pass, exit 0 |
| `make lint` | pass, exit 0, 0 issues |
| `bash scripts/verify-package-layout.sh` | pass, exit 0 |
| `bash scripts/verify-dependency-direction.sh` | pass, exit 0, 6 passed |
| `bash scripts/verify-doc-links.sh` | pass, exit 0 |

## Notes for the plan

- The accepted-history rule above departs from the word "exact" in the lane
  brief. It is needed for the idempotence invariant.
- SU10 can use `ReadUpgradeSource` directly: it reports a partly
  forward-migrated history (`Migrations` longer than 7 and shorter than the
  embedded set) and a closed epoch-1 record (`Recovery.Epoch == 1`,
  `Recovery.Open == false`) without a recovery import.
- `UpgradeSchema` checks the history and then calls `Migrate` outside one
  lock. The fence step (SU2) owns the exclusion of other writers in that
  interval. `Migrate` still refuses an unknown name under its own lock.
