# SU5 proof: the v1.2 upgrade path

Status: **met.** The v1.2 path runs from a v1.2.1 shared deployment through
approve on the v1.2.1 fixture. A process exit after each of the 9 steps
resumes to the same completed state. A rollback at each stop before approve
gives a store set that the v1.2 path accepts. A rollback after approve
refuses. `finish` refuses until the operation is complete and the first
gateway start on the upgraded stores used the approval. Then it deletes only
the captured source keys that did not change.

The SU6 layout fix (merge `2657f41d`) resolved the earlier blocking defect.
See "Blocking defect (resolved)".

## Environment

- Worktree `.worktrees/su5-compose`, branch `codex/su5-compose`. Part 1
  started on `c148ee55`. Part 2 started on `f86b1fc3`. The finish work
  started on `2657f41d`.
- Compose project `su-su5` uses the CI images. PostgreSQL listens on 7961,
  Valkey on 7962, and MinIO on 7963. The MinIO binary comes from
  `scripts/build-recovery-object-store.sh`. Each run uses a new MinIO data
  directory.
- Fixture: the SU1 fixture at `STARPORT_UPGRADE_FIXTURE`. The tests read it
  and write nothing there. The tests read the master key from the fixture
  manifest at run time and copy no secret into the repository.
- `GOTOOLCHAIN=go1.27.4 GOWORK=off`.

The store tests skip as `UNVERIFIED` when the fixture variable or a store
variable is not set. CI cannot read the fixture, so CI runs only the unit
tests of this lane. A green CI run is not evidence for the store tests.

## Fail-before

The code before this lane refuses the v1.2.1 fixture at `backup close`.
Database `su5fb` holds the fixture SQL dump (migrations 0001–0007).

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
| Prefix table | `internal/upgrade/convert.go:60` `sourceTable` (an unlisted prefix refuses; an output-only prefix refuses); `convert.go:90` `outputPrefixes`; `convert.go:109` `classify` |
| One conversion | `convert.go:277` `convert`: one operation ID and one bound conversion time for each converter |
| The 9 steps | `internal/upgrade/path_v12.go:95` `newV12Path`: fence, sql-schema, closed-boundary, capture-source, convert, install-kv, install-files, proof, approve |
| Dry run | `upgrade.go:440` `Runner.Inspect`; `path_v12.go:1172` `dryRun` |
| Finish and its gates | `upgrade.go:483` `Runner.Finish`; `upgrade.go:58` `ErrGatewayNotStarted`; `path_v12.go:1088` `finish`; `path_v12.go:1144` `gatewayStarted` |
| Rollback | `path_v12.go:1005` `rollback`; `path_v12.go:1051` `restBoundary` |
| Journal file limit | `path_v12.go:1238` `writeJSON`; `path_v12.go:1267` `checkJournalFileSize` |
| Team rows before convert (decision 6) | `internal/identity/upgrade.go:192` `ReadUpgradeTeamRows`; `upgrade.go:212` `RestoreUpgradeTeamRows` (a named change in the package of another lane, see finding 2) |
| Rolled-back resume message | `upgrade.go:276`: names `starport upgrade run` |
| Fixture loader | `internal/upgrade/fixture_test.go` `loadUpgradeFixture`, `loadUpgradeFixtureAt` |

### Step summary

1. **fence** (`path_v12.go:223`). Apply runs `CheckFence` over `Enumerate`,
   routes the keys through the prefix table, and binds the fenced keyspace in
   the journal. On a resume, Inspect repeats the fence over
   `EnumerateBesideNamespace` and compares with the bound keyspace. Until the
   conversion finishes, the fence also refuses a key in a deployment
   namespace.
2. **sql-schema** (`:293`). Applies the migrations up to the rolled-back set.
3. **closed-boundary** (`:331`). Writes the closed epoch-1 recovery record.
4. **capture-source** (`:401`). Plans the layout and binds the manifest. It
   stages each object by digest and writes the source bundle with
   `recovery.BackupBundle` over the unprefixed source.
5. **convert** (`:632`). Writes the `teams` and `team_budget_origins` rows to
   the journal (`team-rows-before.json`, binding `team-rows-before`) before
   the first conversion. Converts the captured keyspace and sets the team
   budget history IDs. Writes the converted bundle and runs
   `recovery.InspectBundleReferences` on it.
6. **install-kv** (`:752`). Imports the converted records into the namespace.
7. **install-files** (`:810`). `blob.UpgradeLayout` with the bound manifest.
   Each flat v1.2.1 object moves to `retained-v1/<h[0:2]>/<h[2:4]>/<h>` as a
   live publication.
8. **proof** (`:847`). Backs up the installed state over
   `EnumerateBesideNamespace` and compares it with the converted bundle.
   The object archive digest must equal the digest of the captured objects.
9. **approve** (`:936`). Opens the recovery record with
   `upgrade:v1.2:` evidence and writes `recovery:authority:v1`.

No step writes `.starport/import` or `.starport/adoption-closure`.

### Rollback

The rollback (`path_v12.go:1005`) deletes the converted namespaced records
and the authority record. It gives the object store its original objects:
`blob.RollbackUpgradeLayout` restores the plain originals first, then deletes
the publications and the layout receipt. It restores the team rows that
convert kept. Then `restBoundary` brings SQL to a rest state:

- A v1.2.1 migration history stays as it is. This matches the first source
  fingerprint (`UpgradeV12Migrations`, `RecoveryAbsent`).
- A schema that sql-schema changed gets the rest of its migrations and the
  closed epoch-1 witness. This matches the second source fingerprint
  (`UpgradeRolledBackMigrations`, `RecoveryClosedInitial`).
- A witness that holds a record other than the closed epoch 1 or this
  operation's approval refuses with `rollback: closed-boundary: …`. The
  refusal changes no store.

Each part is idempotent. A rollback that stops before the journal closes runs
again with the same result. After approve, the rollback refuses with
`ErrRollbackClosed`.

`RestoreUpgradeTeamRows` runs in one transaction. It deletes the
`team_budget_origins` rows and inserts the kept rows. It sets `teams.record`
back where no writer changed `teams.revision`. Then it reads the rows back and
compares them with the snapshot. A difference gives `ErrCorruptTeam` and
changes nothing, for example a team that a writer added or changed after
convert. The check uses the read-back and not the affected-row count, because
MySQL reports 0 for an update that changes no value.

### Finish

`Runner.Finish` has two gates, in this order:

1. The operation has the status `completed` (decision 2). If not, finish returns
   `ErrNotCompleted` with the status.
2. The first gateway start on the upgraded stores used the approval
   (`gatewayStarted`). The witness must hold this operation's approval, and
   `CheckBootstrap` on that record must return `ErrBootstrapConsumed`. While
   no publication used the bootstrap permission, finish returns
   `ErrGatewayNotStarted`:
   "start the gateway on the upgraded stores before upgrade finish". A
   witness that holds another record refuses with "the recovery witness does
   not hold this operation's approval".

A refusal changes no store. The check is inside the `Runner.Finish`
contract, so the CLI (SU9) calls only `Finish`.

The gateway consumes the permission in its first catalog publication:
`catalog.FleetStore.CommitPublication` calls `Witness.ConsumeBootstrap`
(`internal/catalog/fleet_store.go:268`). The test calls the same
`Witness.ConsumeBootstrap` on the approved record. It writes no record by
hand.

After the gates pass, finish deletes each captured unprefixed key whose value
digest equals the capture. It keeps a key that changed after the capture. It
counts a key that is already absent. It changes no namespaced key. A second
call deletes nothing.

### The meaning of "rotated" (decision Q6)

Decision Q6 tells the operator to rotate the store credentials before
`upgrade run`. The SU8 approval code does not record a rotation. The only
operator statement that the path records is the free-text fence evidence
(`FlagFenceEvidence`, `stores.go:20`). No code can tell if a rotation
occurred, so no code gates on it. The rotation stays an operator step that
the docs require. The finish gate uses the first gateway start, which the
witness records.

## Blocking defect (resolved)

### The defect

v1.2.1 stored a file with `blobs.Put` and read it with `blobs.Get`
(`git show v1.2.1:internal/files/service.go`, lines 223 and 310). The current
files service reads a file with `ReadPublished`. `ReadPublished` reads the
`retained-v1` address and requires the `SPBLOB1L` envelope. Job assets have
the same read path (`internal/jobs/asset.go`). The first SU6 layout move
copied each flat object to the mutable `objects/…` address with no envelope.
Thus, after the move, no v1.2.1 file or job asset was at the address where the
current runtime reads it. The proof step refused each v1.2.1 file:

```text
--- FAIL: TestRunV12ReachesApprove (13.39s)
    path_v12_test.go:178: run su5-run: apply upgrade step proof: proof bundle: recovery reference check failed for record 52c62c2e1a832a421d011ab8e8e4f310583c8be62039d0e2d71a45464839e4ba: files: file record is invalid
```

`TestFixtureV12FileBytesReadableAfterLayout` showed the defect with no SU5
code: `ReadPublished` returned `blob: object not found` for each of the 4
fixture objects after the move.

### The fix

The SU6 lane fixed it on `codex/su6-layout` (`7b151997`, `2b42e232`). This
branch merged it in `2657f41d`. This lane did not change `internal/blob`.

- A flat v1.2.1 object `N` moves to `retained-v1/<h[0:2]>/<h[2:4]>/<h>`,
  where `h = sha256(N)`. It is a live publication. The body is `SPBLOB1L`
  and the payload, and the metadata is `starport-retained: live-v1`.
  `ReadPublished(N)` and `StatPublished(N)` read it.
- `UpgradeLayoutObject` has the field `Publication bool`.
- The rollback restores the plain originals first, then deletes the
  publications and the receipt.

### Evidence after the fix

- `TestFixtureV12FileBytesReadableAfterLayout` reads each of the 4 moved
  fixture objects with `StatPublished` and `ReadPublished` and gets the
  v1.2.1 bytes (`bccaab87`).
- `TestRunV12ReachesApprove` passes: 9 steps done, the witness is open at
  epoch 1 with `upgrade:v1.2:` evidence, and `CheckBootstrap` permits.
- The proof compares the object archive of the installed objects with the
  captured objects. The row `extra publication` of
  `TestRunV12ProofRefusesChangedStores` shows that this compare refuses a
  difference.
- Each rollback row after install-files reads each object with a plain
  v1.2.1 `GetObject` and gets the loaded bytes. No `retained-v1/` object and
  no layout receipt stays.

### No journal holds a layout manifest older than `Publication`

No released build contains SU6 or this lane, so no deployment can hold a
journal with a manifest that has no `Publication` field. This lane adds no
code for such a manifest. The evidence, on 2026-12-03:

```text
$ git tag --contains 859890b0   # the first SU6 commit, the manifest without Publication
(no output)
$ git branch -r --contains 859890b0
  origin/codex/su6-layout
$ for t in $(git tag); do git ls-tree -d --name-only $t internal/upgrade; done
(no output: no tag has internal/upgrade)
```

The newest tag is `v1.4.2` (`78d68bef`). The tags are `v1.2.1`, `v1.3.0`,
`v1.4.0`, `v1.4.1`, and `v1.4.2`. The upgrade runner and its journal exist
only on unreleased branches.

## Tests

All store tests are in `internal/upgrade`. Each loads the fixture into empty
stores.

### Run to approve

- `TestRunV12ReachesApprove` (`path_v12_test.go:196`): 9 steps done, with 0
  refusals. The witness is open at epoch 1 with this operation's evidence,
  and `CheckBootstrap` permits. A rerun of the completed operation returns
  the same approve evidence.
- `TestFixtureV12FileBytesReadableAfterLayout` (`fixture_test.go:441`).
- `TestFixtureLoaderV12` (`fixture_test.go:421`).

### Resume after a process exit at each step

`TestRunV12ResumesAfterExitAtEachStep` (`path_v12_resume_test.go:341`) is
table driven over `v12ResumePoints`. Each of the 9 steps has two rows. One
row exits after the Apply and Verify (`applied:<step>`, before the journal
record). One row exits after the journal record (`recorded:<step>`). That is 18 rows and one
uninterrupted reference row. For each row, the test:

1. Loads the fixture into empty stores.
2. Runs the operation in a child process (`TestV12ExitChild`). The child
   calls `os.Exit` at the checkpoint, so no deferred call, cleanup, or
   connection close runs.
3. Resumes the same operation ID in the test process.
4. Requires the completed status. Compares the end state with the reference
   run of the same operation ID on its own fixture load. The end state holds
   the status, the step records and their evidence, and the journal bindings.
   It also holds the error, the source and converted KV records, the
   keyspace, the objects, and the team rows.
5. Requires that the resume keeps each journal binding and each step record
   that the exited process wrote, with no normalization. From
   `applied:convert` on, the resume keeps the converted bundle digest that
   the exited process bound. The convert step record holds the same digest.
   The approve step of this operation wrote the approved record.

Cross-run normalization (finding 9): a bundle digest, the fenced keyspace
digest, and the record digests cannot be equal across two fixture loads. The
end state uses placeholders for them and compares the KV records with their
expiry relative to the load time. Within one operation, the test compares the
exact digests.

Expired keys (finding 15): `diffEnd` compares the keyspace with the rule of
`keptKeys`. A reference key can be absent only after its expiry, relative to
the load time of the row, passes. The other fields stay exact.
`TestDiffEndKeyExpiry` (`path_v12_resume_test.go:291`) runs with no store. It
accepts a short key that is absent after its expiry. It refuses each other
change:

- A key that is absent before its expiry, a key with no expiry, and a key
  with a longer expiry.
- A changed value, a changed expiry, and an extra key.
- A changed SQL count, an extra object, and a changed field other than the
  store.

### Rollback

`TestRollbackV12BeforeApprove` (`path_v12_rollback_test.go:97`) is table
driven over `v12RollbackPoints`, 11 stops: `recorded:fence`,
`applied:sql-schema`, `recorded:sql-schema`, `recorded:closed-boundary`,
`recorded:capture-source`, `applied:convert`, `recorded:convert`,
`recorded:install-kv`, `applied:install-files`, `recorded:install-files`, and
`recorded:proof`. For each row, the test:

1. Runs the operation `su5-rollback` to the stop. For a stop after
   capture-source, it reads the team rows at capture-source first, before
   convert.
2. Rolls back and stops after the path rollback and before the journal
   closes. Then it calls `Rollback` again, which must give `rolled-back`.
3. Asserts no namespaced key and the unprefixed keys as loaded. A key whose
   absolute expiry passed can be absent.
4. Asserts the raw object listing as loaded, so no `retained-v1/` object and
   no layout receipt. Each object reads with a plain v1.2.1 `GetObject` as
   the loaded bytes.
5. Asserts the `teams` and `team_budget_origins` rows as before convert. The
   stores must select the `v1.2` path in `Stores.Observe`.
6. Resumes `su5-rollback` and asserts `ErrRolledBack` with the text
   `"starport upgrade run" again with a new operation ID`.
7. Asserts that `Finish` refuses the rolled-back operation with
   `ErrNotCompleted` and changes no key.
8. Runs a new operation `su5-rollback-next` to the same stop and asserts the
   same step records. From `applied:convert` on, each team budget of the new
   operation has the history ID of the new operation. The test reads it in
   `team-rows.json` and in `team_budget_origins`.
9. Runs the new operation on to approve and asserts the completed status and
   the approved record.

`TestRollbackV12AfterApproveRefuses` (`:214`) stops after approve's Apply,
after approve's journal record, and after the completed status. At each stop
the rollback refuses with `ErrRollbackClosed` and changes no key, SQL row
count, or object. The witness stays open, and the operation then completes.

`TestRollbackV12CompletesPartialSchema` (`path_v12_boundary_test.go:38`)
stops after the fence and applies migrations 0008 and 0009 the way the
migrator applies each one. That is the state that a sql-schema step leaves
when it stops between two migrations. No exported path can stop there. The
rollback applies the rest of the migrations and writes the closed epoch-1
witness. The keys and objects stay as loaded, the stores select the `v1.2`
path, and a new operation completes.

`TestRollbackV12RefusesForeignWitness` (`:84`) stops after closed-boundary
and closes epoch 1, as a recovery that another operator starts. The
rollback refuses with `rollback: closed-boundary`, changes no store, and the
status does not become `rolled-back`.

### Proof and approve refusals

- `TestRunV12ProofRefusesChangedStores` (`path_v12_proof_test.go:52`)
  changes one store after the install-files record and before proof, in the
  same process. Each row must fail at the proof step, bind no proof, and
  leave the witness closed:
  - `installed keyspace`: a changed namespaced usage record gives "the
    installed keyspace differs from the conversion".
  - `source keyspace`: a new unprefixed key gives "the source keyspace
    changed after the fence".
  - `extra flat object`: a new raw object gives "backup found an unsupported
    object address".
  - `extra publication`: a new publication gives "the installed objects
    differ from the captured source objects".
  - `missing publication`: a deleted publication gives "proof bundle:
    recovery reference check failed".
- `TestRunV12ResumeRefusesDamagedProofBundle` (`:135`) damages a file of the
  journal proof bundle after the proof record. The resume refuses with
  `ErrJournalMismatch` at the proof step, and the witness stays closed.
- `TestApproveV12Refusals` (`:175`): before proof, `applyApprove` refuses,
  because the journal has no proof. After proof, `applyApprove` returns the
  open error of a KV config with no deployment ID. A stopped context makes
  the incarnation read return `context.Canceled`. Before approve,
  `verifyApprove` refuses. With no witness record for the deployment,
  `inspectApprove` and the finish gate return `recovery.ErrClosed`.

  An authority record that another writer put in the namespace after proof
  makes approve refuse. The witness stays closed after each refusal.

### Finish

`TestFinishV12AfterApprove` (`path_v12_finish_test.go:75`):

1. Finish refuses with `ErrNotCompleted` at `recorded:proof` and at
   `applied:approve`, and changes no key.
2. After the run completes, finish refuses with `ErrGatewayNotStarted`. No
   key, SQL row count, object, or witness field changes, and the bootstrap
   permission stays unused.
3. `Witness.ConsumeBootstrap` on the approved record, as the first catalog
   publication does. `CheckBootstrap` then returns `ErrBootstrapConsumed`.
4. The test changes one captured key that does not expire. Finish keeps
   that key and deletes the other captured keys. A key that expired can be
   absent. Finish changes no other key. A second finish deletes nothing.
5. Finish does not change the witness record.
6. `Witness.Close` on the approved record, as a later recovery does. Finish
   then refuses with "does not hold this operation's approval" and changes
   nothing.

### Other tests

- `TestRunV12RefusesNamespacedKey`, `TestRunV12RefusesUnlistedPrefix`,
  `TestInspectV12WritesNothing` (`path_v12_test.go`).
- `TestCheckJournalFileSizeNamesSizeAndLimit` (`path_v12_test.go:336`).
- `TestConvertClassifyV12`, `TestConvertTableV12`,
  `TestConvertRouteV12RefusesByDigest` (`convert_test.go`).
- `internal/identity/upgrade_restore_test.go`, on SQLite and PostgreSQL:
  `TestRestoreUpgradeTeamRowsUndoesTheConversion` and
  `TestRestoreUpgradeTeamRowsRefusesWithoutChange`.

## Acceptance

| # | Item | Result | Evidence |
|---|---|---|---|
| 1 | Run reaches approve with 0 refusals; current is open; CheckBootstrap permits | **met** | `TestRunV12ReachesApprove`. |
| 2 | Each of the 9 steps survives an exit after the step; a resume gives the same converted digest and approved record | **met** | `TestRunV12ResumesAfterExitAtEachStep`: 18 exit points and the reference run, each completed. Within one operation the converted digest is exact. Across two fixture loads, finding 9 applies. |
| 3 | A `{starport:` key before capture refuses with no change; an unlisted prefix refuses | **met** | `TestRunV12RefusesNamespacedKey`: a namespaced key added after the fence refuses the resume, and a new run gets `ErrUnknownFingerprint`; the keyspace, SQL row counts, and objects are equal before and after. `TestRunV12RefusesUnlistedPrefix`: the fence refuses with the key digest, and no store changes. `TestConvertRouteV12RefusesByDigest`. |
| 4 | Rollback before approve: no namespaced key, no receipt, flat objects back, a state that a fingerprint accepts; rollback after approve refuses | **met** | `TestRollbackV12BeforeApprove`: 11 stops, 3 of them after install-files. `TestRollbackV12AfterApproveRefuses`: 3 stops. `TestRollbackV12CompletesPartialSchema`, `TestRollbackV12RefusesForeignWitness`. |
| 4b | Team rows as before convert | **met** | `TestRollbackV12BeforeApprove` (each row from `applied:convert` on); `TestRestoreUpgradeTeamRowsUndoesTheConversion`; `TestRestoreUpgradeTeamRowsRefusesWithoutChange`. Commit `c0ca22f7`. |
| 5 | Run, rollback, Run with a new op ID reaches approve; a resume of the rolled-back op refuses and names `starport upgrade run` | **met** | `TestRollbackV12BeforeApprove`: at each of 11 stops the resume refuses with `ErrRolledBack` and names the command; the new operation reaches the same stop with its own team history IDs and then completes with an approved record. |
| 6 | Inspect writes nothing | **met** | `TestInspectV12WritesNothing`: the keyspace (each key, value digest, and expiry), the SQL row count of each table, and the object list are equal before and after; the journal root is empty after. |
| 7 | Finish deletes only matching keys, keeps a changed key; a second call deletes nothing | **met** | `TestFinishV12AfterApprove`, with the two gates. Each row of `TestRollbackV12BeforeApprove` checks that finish refuses a rolled-back operation. |
| — | Snapshot limit (finding 12) | **met** | `87f77512`: `writeJSON` refuses a journal file over 256 MiB with its size and the limit. Convert writes the team-row snapshot before the first conversion. `TestCheckJournalFileSizeNamesSizeAndLimit`. |
| — | Cache keys dropped | **met** | `TestInspectV12WritesNothing` seeds `starport:v1:<id>:cache:seeded`: the plan counts 1 dropped record and no cache output. `TestConvertClassifyV12`. |
| — | Production registry holds exactly the v1.2 path | **met** | `TestProductionRegistryHoldsV12`. |

## Verification

The commands ran on `d038e04b` in the worktree, with the store variables set
unless the row says otherwise. The next commit changes only this record and
the CHANGELOG entry. The counts are `--- PASS` lines: the first number counts
top-level tests, and the number in parentheses also counts subtests.

| Command | Result |
|---|---|
| `go test ./internal/upgrade -count=1 -timeout 30m -v -coverprofile=…` | exit 0, 720.5 s: 50 pass (119), 0 fail, 1 skip (`TestV12ExitChild`) |
| same with `-race`, no profile | exit 0, 1549.2 s: 50 pass (119), 0 fail, 1 skip, no data race |
| `go test ./internal/blob ./internal/identity -count=1 -timeout 20m -v` | exit 0: blob 87 pass (272), 0 skip; identity 80 pass (203), 8 MySQL subtests skip as `UNVERIFIED` (no MySQL store) |
| `go test ./internal/upgrade -count=1 -timeout 10m -v` with no fixture and no store variable | exit 0: 31 pass (57), 20 skip (58), 57 of them `UNVERIFIED` (the other one is `TestV12ExitChild`) |
| `go vet ./internal/upgrade ./internal/identity ./internal/recovery` | exit 0 |
| `make lint` | exit 0, 0 issues |
| `bash scripts/verify-package-layout.sh` | exit 0 |
| `bash scripts/verify-dependency-direction.sh` | exit 0, 6 passed |
| `bash scripts/verify-doc-links.sh` | exit 0 |
| `bash scripts/verify-credential-sharing.sh` | exit 0, 23 passed |
| `bash scripts/verify-enterprise-readiness.sh` | exit 0, 33 passed |

Other Go runs on the machine raised the load during these runs, so the
times are longer than in the earlier runs. Under `-race`, the longest resume
row took 34.7 s. The longest rollback row took 66.0 s
(`recorded:install-kv`), because each rollback row also runs a new operation
to approve. The resume compare and the rollback checks let a fixture key
whose expiry passed be absent (findings 11 and 15). So the row time does not
change the result.

The earlier `-race` run on `4eb85f09` failed in one resume row. Finding 15
gives the cause and the change in `d038e04b`.

Free disk stayed above 50 GiB during the runs.

### Code that no test runs

The coverage profile of the full store run gives 81.5 % of the statements of
`internal/upgrade`. In the functions of the finish brief, only these blocks
do not run:

- `applyProof` (`path_v12.go:865`, `:869`, `:873`, `:877`, `:881`, `:890`,
  `:897`, `:907`, `:911`, `:917`): the I/O error returns of the journal, the
  backup, and the store reads. A test needs fault injection to reach them.
- `applyApprove`: `:969` and `:982`. No input reaches them. `OpenValkey`
  always returns a `*ValkeyStore`, which reports an incarnation.
  `ApproveUpgrade` returns the evidence that `approvalEvidence` calculates
  from the same digests.
- `rollback` (`:1008`–`:1041`) and `restBoundary` (`:1066`, `:1073`): the
  error returns of the journal reads, the store writes, and a failed schema
  Apply in a rollback.
- `finish` (`:1091`–`:1133`): the error returns of the journal and the
  capture read. Also the error returns of the store deletes. `:1098` needs a completed operation with no
  source capture. The steps cannot make that state.
- `gatewayStarted` (`:1154`, `:1162`): an error from `Witness.Current` after
  `inspectApprove` read the same record, and an error from `CheckBootstrap`
  that is not `ErrBootstrapConsumed`.

## Findings that change the plan

1. **The SU6 fix resolved the layout defect.** It moves each flat v1.2.1
   object to its publication address. No journal can hold a manifest older
   than `Publication` (see the evidence above).
2. **Decision 6 was not met, and it is now met (a named change in
   `internal/identity`).** The rollback did not restore `teams.record` or
   `team_budget_origins`. A new operation then reused the history ID of the
   rolled-back operation with no error. A restore of `team_budget_origins`
   alone would fail, because `UpgradeTeamBudgets` refuses an origin row whose
   history ID `teams.record` does not hold. Thus the restore covers both
   tables. The change adds `UpgradeTeamRows`, `ReadUpgradeTeamRows`, and
   `RestoreUpgradeTeamRows` to `internal/identity/upgrade.go`, which another
   lane owns.
3. The legacy object archive and the staged portable archive have different
   digests, because the tar holds addresses. Capture compares object counts,
   and `copyObject` checks the size and SHA-256 of each object against the
   layout plan.
4. Bundle digests depend on the operation, so a new operation ID gives new
   digests.
5. A closed client can stay in `CLIENT LIST` for a short time, so a quick
   resume can see the fence open. The fence refuses, and a rerun retries.
6. `probeLayout` writes the layout receipt on an empty prefix, so the
   fingerprint uses `PlanUpgradeLayout`, which writes nothing.
7. The compares ignore `recovery:authority:v1`, which approve writes.
8. A writer can add a key in the namespace of this deployment after the
   fence. Until the conversion finishes, the fence Inspect on a resume
   refuses that key (`path_v12.go:245`). This extends decision 3.
9. **Cross-run digest equality cannot hold.** A bundle manifest holds its
   start and finish wall times. Each record digest holds the absolute
   expiry. Two runs on two fixture loads never give the same bundle digest.
   Acceptance item 2 holds within one operation. To compare with an
   uninterrupted run, compare the KV records with relative expiries.
10. **Rollback before closed-boundary: no path accepted the store.** It had
    the full migrations and no recovery record. The rollback ran after
    sql-schema. The rollback now completes the schema and writes the closed epoch-1
    witness (commit `c0ca22f7`). This lane rejected a third source
    fingerprint. The rolled-back migration set equals the current release.
    Thus that fingerprint would also match a current-release store with no
    witness.
11. **Six fixture keys live for less than 60 seconds** (rate limit, provider
    latency, and provider health keys). Each test row loads the fixture with
    its own base time and compares relative expiries. The rollback and
    finish checks let a key whose absolute expiry passed be absent.
12. **Resolved: a team-row snapshot over the journal file limit.** Each
    journal read stops at 256 MiB. The writes did not check the limit.
    A deployment with more than 256 MiB of team rows could convert once.
    After that, the operation could not resume or roll back. `87f77512`
    makes `writeJSON` refuse a file over the limit. Convert writes the snapshot before the first
    conversion, so the refusal comes before a team row changes.
13. **Finish refuses after a later recovery.** The gate requires that the
    witness holds this operation's approval. A recovery that closes epoch 1
    replaces that record, so finish refuses from then on. The unprefixed
    source keys then stay in the store. The runtime does not read them, but
    they use space. The plan must say if a recovery before finish needs
    another path to delete them.
14. **A consumed bootstrap does not prove a commit.** It shows the start of
    a publication. The witness function `ConsumeBootstrap` closes the
    permission before the KV publication. Its comment says that it does not
    prove a KV commit.

    The rest of this finding is an inference from that comment, and no test
    runs it. If the first publication fails after that, the gateway requires
    a recovery, and finding 13 applies. Before the recovery, finish can
    delete the source keys. Rollback is already closed after approve, so the
    source keys do not enable a rollback.
15. **A slow resume row fails.** In the `-race` run on `4eb85f09`, the row
    `recorded:fence` ran for 66.5 s. Other Go runs on the machine held the
    load average at 15 to 16 on 12 cores. The six keys of finding 11 expired during the row. Their
    relative expiries are 55.8 s to 59.8 s.

    The resume compare of `TestRunV12ResumesAfterExitAtEachStep` requires
    each key of the reference run. It does not use the expiry rule of the
    rollback checks. So the row failed, and only these six keys were absent.
    All other rows passed.

    Lead decision: the resume compare accepts a reference key that is
    absent because its fixture expiry passed. It uses the one rule of
    `keptKeys`, the rule of the rollback checks. Each other compare stays
    exact. A key that is absent before its expiry, a changed value, and an
    extra key still fail. `TestDiffEndKeyExpiry` proves each case.
