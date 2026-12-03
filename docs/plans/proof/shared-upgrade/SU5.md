# SU5 proof: the v1.2 upgrade path

Status: **blocked at the proof step.** The path has its 9 steps, the prefix
table, the `Stores` injection, `Runner.Inspect`, `Runner.Finish`, the
rollback, and a fixture loader. On the v1.2.1 fixture, steps 1–7 pass. A
process exit after each of steps 1–7 resumes to the same end state. A
rollback at each stop before install-files gives a store set that the v1.2
path accepts, with the team rows as before convert (decision 6). The proof
step refuses each v1.2.1 file, because of a defect in another lane that also
affects each v1.2.1 job asset (see "Blocking defect"). Thus the run does not
reach approve, and the acceptance items that need approve wait for the fix.

## Environment

- Worktree `.worktrees/su5-compose`, branch `codex/su5-compose`. Part 1
  started on `c148ee55`. Part 2 started on `f86b1fc3`.
- Compose project `su-su5` with the CI images: PostgreSQL on 7961 and Valkey
  on 7962. MinIO from `scripts/build-recovery-object-store.sh` on 7963.
- Fixture: the SU1 fixture at `STARPORT_UPGRADE_FIXTURE`. The tests read it
  and write nothing there. The tests read the master key from the fixture
  manifest at run time and copy no secret into the repository.
- `GOTOOLCHAIN=go1.27.4 GOWORK=off`.

The store tests skip as `UNVERIFIED` when the fixture variable or a store
variable is not set. CI cannot read the fixture, so CI runs only the unit
tests of this lane.

## Fail-before

The current code refuses the v1.2.1 fixture at `backup close`. Database
`su5fb` holds the fixture SQL dump (migrations 0001–0007).

```text
$ psql -d su5fb -Atc 'select count(*), max(name) from schema_migrations'
7|0007_audit_request_id.sql

$ STARPORT_STORAGE_SQL_MODE=postgres \
  STARPORT_STORAGE_SQL_POSTGRES_URL='postgres://postgres@127.0.0.1:7961/su5fb?sslmode=disable' \
  STARPORT_STORAGE_MODE=valkey STARPORT_STORAGE_VALKEY_URL=redis://127.0.0.1:7962/12 \
  STARPORT_FILES_BACKEND=objectstore STARPORT_FILES_OBJECT_STORE_BUCKET=su5fb \
  STARPORT_FILES_OBJECT_STORE_ENDPOINT=http://127.0.0.1:7963 \
  STARPORT_FILES_OBJECT_STORE_REGION=us-east-1 STARPORT_FILES_OBJECT_STORE_PREFIX=fixture \
  STARPORT_FILES_OBJECT_STORE_ACCESS_KEY_ID=… STARPORT_FILES_OBJECT_STORE_SECRET_ACCESS_KEY=… \
  starport-cur backup close --json
read catalog recovery record: ERROR: relation "catalog_recovery" does not exist (SQLSTATE 42P01)
exit 1

$ psql -d su5fb -Atc 'select count(*), max(name) from schema_migrations'
7|0007_audit_request_id.sql
```

`starport-cur` is `go build ./cmd/starport` of this worktree. Before this
lane, the production registry was empty, so `Runner.Run` refused each source
with `ErrUnknownFingerprint`.

## What this lane adds

| Item | Location |
|---|---|
| Path registration | `internal/upgrade/path.go:190` `var registered []func(Stores) Path`; `path.go:195` `Registered(stores Stores) (*Registry, error)` |
| Optional path fields | `path.go:82` `DryRun`, `path.go:85` `Finish` |
| Store handles and fingerprint | `internal/upgrade/stores.go:26` `Stores`; `stores.go:86` `Stores.Observe`; `stores.go:20` `FlagFenceEvidence` |
| Prefix table | `internal/upgrade/convert.go:60` `sourceTable` (unlisted refuses; output-only prefixes refuse); `convert.go:90` `outputPrefixes`; `convert.go:109` `classify` |
| One conversion | `convert.go:277` `convert`: one operation ID and one bound conversion time for every converter |
| The 9 steps | `internal/upgrade/path_v12.go:95` `newV12Path`: fence, sql-schema, closed-boundary, capture-source, convert, install-kv, install-files, proof, approve |
| Dry run | `upgrade.go:436` `Runner.Inspect`; `path_v12.go:1141` `dryRun` |
| Finish | `upgrade.go:477` `Runner.Finish`; `path_v12.go:1087` `finish` |
| Rollback | `path_v12.go:1005` `rollback`; `path_v12.go:1051` `restBoundary` |
| Team rows before convert (decision 6) | `internal/identity/upgrade.go:192` `ReadUpgradeTeamRows`; `upgrade.go:212` `RestoreUpgradeTeamRows` (named change in another lane's package, see finding 2) |
| Rolled-back resume message | `upgrade.go:272`: names `starport upgrade run` |
| Fixture loader | `internal/upgrade/fixture_test.go` `loadUpgradeFixture`, `loadUpgradeFixtureAt` |

### Step summary

1. **fence** (`path_v12.go:223`). Apply runs `CheckFence` over `Enumerate`,
   routes the keys through the prefix table, and binds the fenced keyspace in
   the journal. On a resume, Inspect repeats the fence over
   `EnumerateBesideNamespace` and compares with the bound keyspace. Until the
   conversion is done, a key in a deployment namespace also refuses.
2. **sql-schema** (`:293`). Applies the migrations up to the rolled-back set.
3. **closed-boundary** (`:331`). Writes the closed epoch-1 recovery record.
4. **capture-source** (`:401`). Plans the layout and binds the manifest,
   stages each object by digest, and writes the source bundle with
   `recovery.BackupBundle` over the unprefixed source.
5. **convert** (`:632`). Keeps the `teams` and `team_budget_origins` rows in
   the journal (`team-rows-before.json`, binding `team-rows-before`) before
   the first conversion. Converts the captured keyspace, sets the team budget
   history IDs, writes the converted bundle, and runs
   `recovery.InspectBundleReferences` on the full converted bundle.
6. **install-kv** (`:752`). Imports the converted records into the namespace.
7. **install-files** (`:810`). `blob.UpgradeLayout` with the bound manifest.
8. **proof** (`:847`). Backs up the installed state over
   `EnumerateBesideNamespace` and checks it against the converted bundle.
9. **approve** (`:936`). Opens the recovery record with
   `upgrade:v1.2:` evidence and writes `recovery:authority:v1`.

No step writes `.starport/import` or `.starport/adoption-closure`.

### Rollback

The rollback (`path_v12.go:1005`) deletes the converted namespaced records
and the authority record, gives the object store its original objects, and
restores the team rows that convert kept. Then `restBoundary` brings SQL to a
rest state:

- A v1.2.1 migration history stays as it is. This matches the first source
  fingerprint (`UpgradeV12Migrations`, `RecoveryAbsent`).
- A schema that sql-schema changed gets the rest of its migrations and the
  closed epoch-1 witness. This matches the second source fingerprint
  (`UpgradeRolledBackMigrations`, `RecoveryClosedInitial`).

Each part is idempotent. A rollback that stops before the journal closes runs
again with the same result.

`RestoreUpgradeTeamRows` runs in one transaction. It deletes the
`team_budget_origins` rows, inserts the kept rows, and sets `teams.record`
back where `teams.revision` is unchanged. Then it reads the rows back and
compares them with the snapshot. A difference (for example, a team added or
changed after convert) gives `ErrCorruptTeam` and changes nothing. The check
uses the read-back and not the affected-row count, because MySQL reports 0
for an update that changes no value.

## Blocking defect: v1.2.1 objects are unreadable after the layout move

v1.2.1 stored a file with `blobs.Put` and read it with `blobs.Get`
(`git show v1.2.1:internal/files/service.go`, lines 223 and 310). The current
files service reads a file with `ReadPublished` (`internal/files/service.go:331`,
`output.go:159`). `ReadPublished` reads the `retained-v1` address and requires
the `SPBLOB1L` envelope (`internal/blob/objectstore_publication.go:74`). The
recovery check of a ready file calls `files.VerifyRecoveryRecord`, which calls
`StatPublished`.

`blob.UpgradeLayout` (SU6) copies each flat v1.2.1 object to
`legacyBlobAddress(name)`, which is the mutable `objects/…` address, with no
envelope. The SU4d files converter keeps the blob key. Thus, after the move,
no v1.2.1 file is at the address where the current runtime reads it.

Job assets have the same defect. v1.2.1 wrote an asset with `assets.Put` and
read it with `assets.Get` (`git show v1.2.1:internal/jobs/asset.go`, lines 77
and 116). The current `internal/jobs` reads assets with `ReadPublished` at 5
sites (for example `internal/jobs/asset.go:147`). The fixture's 24-byte
object `b1383fc3…` is a video asset, and it fails in the test below too. A
fix for files only would stop at the next record.

No current mechanism publishes a legacy object. `.starport/import` and
`.starport/adoption-closure` are control records. The populated claim
(`internal/blob/populated_claim.go:340`) only verifies objects that already
carry the envelope and metadata. Thus decision 6, which forbids those
records, does not cause the defect.

Both lanes' tests hid this. The SU6 layout tests read with `Get`
(`checkUpgradedReads`), and the SU4d tests seeded objects with `Publish`.

Proof in isolation (no SU5 code in the loop):
`TestFixtureV12FileBytesReadableAfterLayout` loads the 4 fixture objects at
their flat names, runs `blob.PlanUpgradeLayout` and `blob.UpgradeLayout`, and
reads each one. `Get` returns the bytes. `ReadPublished` fails:

```text
--- FAIL: TestFixtureV12FileBytesReadableAfterLayout (0.61s)
    fixture_test.go:461: ReadPublished 78e06f7777594651ab1d738997c6e92c after the layout move: blob: object not found (the current files service reads this way)
    fixture_test.go:461: ReadPublished b1383fc3faf44c86bbe012ebb06f2c79 after the layout move: blob: object not found (the current files service reads this way)
    fixture_test.go:461: ReadPublished e702dc55fb9a42b5844fb48fbe1795d7 after the layout move: blob: object not found (the current files service reads this way)
    fixture_test.go:461: ReadPublished 38e74e2eedff4a05bca3d39947e84712 after the layout move: blob: object not found (the current files service reads this way)
```

The same defect stops the path:

```text
--- FAIL: TestRunV12ReachesApprove (13.39s)
    path_v12_test.go:178: run su5-run: apply upgrade step proof: proof bundle: recovery reference check failed for record 52c62c2e1a832a421d011ab8e8e4f310583c8be62039d0e2d71a45464839e4ba: files: file record is invalid
```

Record `52c62c2e…` is the same file record that the census found at layer L2.

The lead sent the fix to the SU6 lane on `codex/su6-layout`: a flat v1.2.1
object moves to `retained-v1/<addr(key)>` as a live publication, and the
rollback restores the plain original. This lane did not change
`internal/blob`.

Note: the capture step stages objects with `Publish` on a private filesystem
store, so the convert check passes on a shape that install-files does not
produce. The convert pass is not evidence that the installed files are
readable.

## Part 2 tests

### Resume after a process exit at each step

`TestRunV12ResumesAfterExitAtEachStep` (`internal/upgrade/path_v12_resume_test.go`)
is table driven over `v12ResumePoints`: an exit after the Apply and Verify of
each of steps 1–7 (`applied:<step>`, before the journal record) and after its
journal record (`recorded:<step>`). That is 14 rows. To extend the table to
steps 8 and 9 after the fix, add the `proof` and `approve` points.

For each row, the test:

1. loads the fixture into empty stores;
2. runs the operation in a child process (`TestV12ExitChild`) that calls
   `os.Exit` at the checkpoint, so no deferred call, cleanup, or connection
   close runs;
3. resumes the same operation ID in the test process;
4. compares the end state with an uninterrupted run of the same operation ID
   on its own fixture load. The end state holds the status, the step records
   and their evidence, the journal bindings, the error, the source and
   converted KV records, the keyspace, the objects, and the team rows;
5. requires that the resume keeps each journal binding and each step record
   that the exited process wrote, with no normalization. From
   `applied:convert` on, the journal binds a converted bundle before the
   resume, and the resume keeps that exact digest. The convert step record
   holds the same digest.

Both runs stop at the proof step (the blocking defect), so today the end
state is "failed at proof" for both. The rows have the same end state.

Cross-run normalization (finding 9): a bundle digest, the fenced keyspace
digest, and the record digests cannot be equal across two fixture loads. The
end state uses placeholders for them and compares the KV records with their
expiry relative to the load time. Within one operation, the test compares the
exact digests.

### Rollback before install-files

`TestRollbackV12BeforeInstallFiles` (`internal/upgrade/path_v12_rollback_test.go`)
is table driven over `v12RollbackPoints`: `recorded:fence`,
`applied:sql-schema`, `recorded:sql-schema`, `recorded:closed-boundary`,
`recorded:capture-source`, `applied:convert`, `recorded:convert`, and
`recorded:install-kv`. For each row, the test:

1. runs the operation `su5-rollback` to the stop. For a stop after
   capture-source, it reads the team rows at capture-source first, before
   convert;
2. rolls back and stops after the path rollback and before the journal
   closes, then calls `Rollback` again, which must give `rolled-back`;
3. asserts no namespaced key, the unprefixed keys as loaded (a key whose
   absolute expiry passed may be absent), the objects as loaded, the
   `teams` and `team_budget_origins` rows as before convert, and that
   `Stores.Observe` selects the `v1.2` path;
4. resumes `su5-rollback`, and asserts `ErrRolledBack` with the text
   `"starport upgrade run" again with a new operation ID`;
5. runs a new operation `su5-rollback-next` to the same stop and asserts the
   same step records (name and state);
6. from `applied:convert` on, asserts that each team budget of the new
   operation has the history ID of the new operation, in `team-rows.json`
   and in `team_budget_origins`.

Fail-before, on `9ad3ae82` with no fix: 3 rows pass and 4 fail (the
`applied:sql-schema` row came later).

```text
path_v12_rollback_test.go:115: the rolled-back stores select path "", upgrade source is not a supported release: fingerprint cb6ff86e…; want "v1.2"
path_v12_rollback_test.go:108: the team rows differ from the rows before convert:
path_v12_rollback_test.go:145: team cbb37fe3-… has history ID a224d63a… and origin a224d63a…|0; want 4921b103… of the new operation
--- FAIL: TestRollbackV12BeforeInstallFiles/recorded:sql-schema
--- FAIL: TestRollbackV12BeforeInstallFiles/applied:convert
--- FAIL: TestRollbackV12BeforeInstallFiles/recorded:convert
--- FAIL: TestRollbackV12BeforeInstallFiles/recorded:install-kv
```

`a224d63a…` is the history ID of the rolled-back operation. The new
operation reused it with no error, because `UpgradeTeamBudgets` keeps an
existing origin row. After commit `c0ca22f7`, all 8 rows pass.

### Team row restore

`internal/identity/upgrade_restore_test.go`, on SQLite and PostgreSQL:

- `TestRestoreUpgradeTeamRowsUndoesTheConversion`: snapshot, upgrade,
  restore; the rows equal the snapshot; a second restore gives the same
  rows; a later upgrade with another operation gets its own history IDs.
- `TestRestoreUpgradeTeamRowsRefusesWithoutChange`: a team added after the
  snapshot and a changed revision each give `ErrCorruptTeam` and change no
  row; a nil database gives `ErrRepositoryRequired`.

## Acceptance

| # | Item | Result | Evidence |
|---|---|---|---|
| 1 | Run reaches approve with 0 refusals; current is open; CheckBootstrap permits | **waits for the fix** | `TestRunV12ReachesApprove` fails at the proof step (blocking defect). Steps 1–7 pass. |
| 2 | Each of the 9 steps survives an exit after the step; a resume gives the same converted digest and approved record | **met for steps 1–7; steps 8–9 wait for the fix** | `TestRunV12ResumesAfterExitAtEachStep`: 14 exit points and the reference run pass. The approved record needs the fix. |
| 3 | A `{starport:` key before capture refuses with no change; an unlisted prefix refuses | **met** | `TestRunV12RefusesNamespacedKey`: a namespaced key added after the fence refuses the resume, and a new run gets `ErrUnknownFingerprint`; the keyspace, SQL row counts, and objects are equal before and after. `TestRunV12RefusesUnlistedPrefix`: the fence refuses with the key digest, and no store changes. `TestConvertRouteV12RefusesByDigest`: unlisted and output-only prefixes refuse by digest. |
| 4 | Rollback before approve: no namespaced key, no receipt, flat objects back, a state that a fingerprint accepts; rollback after approve refuses | **met before install-files; after install-files waits for the fix** | `TestRollbackV12BeforeInstallFiles`: 8 stops. Before install-files no layout receipt exists, and the objects equal the load. The rollback after install-files and after approve needs the fix. |
| 4b | Team rows as before convert | **met** | `TestRollbackV12BeforeInstallFiles` (rows `applied:convert`, `recorded:convert`, `recorded:install-kv`); `TestRestoreUpgradeTeamRowsUndoesTheConversion`; `TestRestoreUpgradeTeamRowsRefusesWithoutChange`. Commit `c0ca22f7`. |
| 5 | Run, rollback, Run with a new op ID reaches approve; a resume of the rolled-back op refuses and names `starport upgrade run` | **partly met; approve waits for the fix** | `TestRollbackV12BeforeInstallFiles`: the resume refuses with `ErrRolledBack` and names the command; the new operation reaches the same stop with the same step records and its own team history IDs. Reaching approve needs the fix. |
| 6 | Inspect writes nothing | **met** | `TestInspectV12WritesNothing`: the keyspace (every key, value digest, and expiry), the SQL row count of each table, and the object list are equal before and after; the journal root is empty after. `TestRunV12RefusesUnlistedPrefix` runs Inspect and then Run with the same operation ID: the run opens the operation and reaches the fence step. |
| 7 | Finish deletes only matching keys, keeps a changed key; a second call deletes nothing | **waits for the fix** | Finish refuses unless the status is completed, and no run completes. |
| — | Cache keys dropped | **met** | `TestInspectV12WritesNothing` seeds `starport:v1:<id>:cache:seeded`: the plan counts 1 dropped record and no cache output. `TestConvertClassifyV12`. |
| — | Production registry holds exactly the v1.2 path | **met** | `TestProductionRegistryHoldsV12`. |

The proof also requires that the proof bundle's object archive digest equals
the source bundle's. Both archives use portable addresses, but no run has
reached that check, so it is unproven.

## Verification

Part 2 commands ran in the worktree with the store variables set, unless
the row says otherwise. The `-run V12` run, the identity run, the no-fixture
run, vet, lint, and the scripts ran on `e38dbce1`. The full plain run and
the full `-race` run started on an uncommitted tree. That tree had the same
content as `e38dbce1`: the two commits added it with no edit between. The
`-run V12` run on `e38dbce1` covers each store-backed test of this lane.

| Command | Result |
|---|---|
| `go test ./internal/upgrade -count=1 -timeout 30m -v` on `f86b1fc3` (item 1) | exit 1: 37 pass, 2 fail (`TestFixtureV12FileBytesReadableAfterLayout`, `TestRunV12ReachesApprove`) |
| same with `-race` on `f86b1fc3` | exit 1: 37 pass, 2 fail (the same two), no data race |
| `go test ./internal/upgrade -run V12 -count=1 -v -timeout 30m` | exit 1: 10 pass, 2 fail (the same two), 1 skip (`TestV12ExitChild`); 33 pass lines with subtests |
| `go test ./internal/upgrade -count=1 -v -timeout 30m` | exit 1: 39 pass, 2 fail (the same two), 1 skip (`TestV12ExitChild`); 82 pass lines with subtests; 216.6 s |
| same with `-race` | exit 1: 39 pass, 2 fail (the same two), 1 skip; 82 pass lines; no data race; 413.8 s; the longest row 27.3 s |
| `go test ./internal/identity -count=1 -v -timeout 15m` | exit 0: 80 pass; 203 pass lines with subtests; 8 MySQL subtests skip (no MySQL store) |
| `go test ./internal/upgrade -count=1 -v -timeout 10m` without `STARPORT_UPGRADE_FIXTURE` | exit 0: 35 pass, 7 skip; 30 skips with subtests, 29 of them `UNVERIFIED` (the 30th is `TestV12ExitChild`) |
| `go vet ./internal/upgrade/... ./internal/identity/...` | exit 0 |
| `make lint` | exit 0, 0 issues |
| `bash scripts/verify-package-layout.sh` | exit 0 |
| `bash scripts/verify-dependency-direction.sh` | exit 0, 6 passed |
| `bash scripts/verify-doc-links.sh` | exit 0 |
| `bash scripts/verify-credential-sharing.sh` | exit 0, 23 passed |
| `bash scripts/verify-enterprise-readiness.sh` | exit 0, 33 passed |

The part 1 counts (before `527c7402`) were: `-run V12` 8 pass and 2 fail;
the full package 57 pass and 2 fail; without the fixture 53 pass and 6 skip.

CI cannot read the fixture, so the two failing tests skip in CI. A green CI
does not show the blocker.

### Code that no test has executed

`finish`, `inspectApprove`, `applyApprove`, `verifyApprove`, the part of
`applyProof` after the reference check of the proof bundle, and the rollback
of the layout move (`RollbackUpgradeLayout` with a receipt) have never
executed. Each needs the fix.

In `restBoundary`, the branch that applies a partial schema (the
sql-schema Inspect gives pending) and the branch that refuses (any other
state) have not executed. The test stops after a complete schema Apply, so
only the witness branch runs.

## Findings that change the plan

1. **Blocking: v1.2.1 file bytes are unreadable after the layout move.** See
   above. The fix is on `codex/su6-layout`.
2. **Decision 6 was not met, and it is now met (named change in
   `internal/identity`).** The rollback did not restore `teams.record` or
   `team_budget_origins`. A new operation then silently reused the history
   ID of the rolled-back operation. A restore of `team_budget_origins` alone
   would fail: the rows would refer to a history ID that `teams.record` does
   not hold, and `UpgradeTeamBudgets` refuses that with `ErrCorruptTeam`.
   Thus the restore covers both. The change adds `UpgradeTeamRows`,
   `ReadUpgradeTeamRows`, and `RestoreUpgradeTeamRows` to
   `internal/identity/upgrade.go`, which another lane owns.
3. The legacy object archive and the staged portable archive have different
   digests, because the tar holds addresses. Capture compares object counts,
   and `copyObject` checks each object's size and SHA-256 against the layout
   plan.
4. Bundle digests depend on the operation, so a new operation ID gives new
   digests.
5. A closed client can stay in `CLIENT LIST` for a short time, so a quick
   resume can see the fence open. The fence refuses, and a rerun retries.
6. `probeLayout` writes the layout receipt on an empty prefix, so the
   fingerprint uses `PlanUpgradeLayout`, which writes nothing.
7. The compares ignore `recovery:authority:v1`, which approve writes.
8. Before this lane's fix, a key in this deployment's namespace that a writer
   added after the fence was not seen on a resume until a later step, after
   the SQL steps had run. The fence now refuses it until the conversion is
   done (`path_v12.go:245`). This extends decision 3: until the conversion
   is done, the fence Inspect on a resume also runs `Enumerate` through
   `Stores.namespaced`.
9. **Cross-run digest equality cannot hold.** A bundle manifest holds its
   start and finish wall times, and each record digest holds the absolute
   expiry. Two runs on two fixture loads never give the same bundle digest.
   Acceptance item 2 ("the same converted digest") holds within one
   operation: the resume keeps the digest that the exited process bound. To
   compare with an uninterrupted run, compare the KV records with relative
   expiries.
10. **A rollback after sql-schema and before closed-boundary left a store
    that no path accepts** (the full migrations with no recovery record). The
    rollback now completes the schema and writes the closed epoch-1 witness
    (commit `c0ca22f7`). A third source fingerprint was rejected: the
    rolled-back migration set equals the current release, so that
    fingerprint would also match a current-release store with no witness.
11. **Six fixture keys live for less than 60 seconds** (rate limit, provider
    latency, and provider health keys). A test that loads the fixture once
    and runs for minutes loses them. Each test row loads the fixture with
    its own base time and compares relative expiries. The rollback test lets
    a key whose absolute expiry passed be absent. The proof and approve rows
    must keep each row under one minute or use the same rule. Under
    `-race`, the longest row took 27.3 s.
12. `team-rows-before.json` holds the `teams.record` of each team, not only
    the teams with a budget. It has the same 256 MiB journal file bound as
    `team-rows.json`. The write does not check the bound, but each read
    does. Thus a deployment whose team rows are more than 256 MiB converts
    once and then cannot resume convert or roll back. This lane did not
    change the bound. A smaller snapshot (only the teams that
    `UpgradeTeamBudgets` changes) is possible if the lead wants it.
