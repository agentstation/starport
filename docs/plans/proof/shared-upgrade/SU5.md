# SU5 proof: the v1.2 upgrade path

Status: **blocked at the proof step.** The path has its 9 steps, the prefix
table, the `Stores` injection, `Runner.Inspect`, `Runner.Finish`, the
rollback, and a fixture loader. On the v1.2.1 fixture, steps 1–7 pass. The
proof step refuses each v1.2.1 file, because of a defect in another lane
that also affects each v1.2.1 job asset
(see "Blocking defect"). Thus the run does not reach approve, and the
acceptance items that need approve are not met.

## Environment

- Worktree `.worktrees/su5-compose`, branch `codex/su5-compose`, on
  `c148ee55`.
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
| The 9 steps | `internal/upgrade/path_v12.go:93` `newV12Path`: fence, sql-schema, closed-boundary, capture-source, convert, install-kv, install-files, proof, approve |
| Dry run | `upgrade.go:436` `Runner.Inspect`; `path_v12.go:1082` `dryRun` |
| Finish | `upgrade.go:477` `Runner.Finish`; `path_v12.go:1028` `finish` |
| Rollback | `path_v12.go:990` `rollback` |
| Rolled-back resume message | `upgrade.go:272`: names `starport upgrade run` |
| Fixture loader | `internal/upgrade/fixture_test.go:66` `loadUpgradeFixture` |

### Step summary

1. **fence** (`path_v12.go:221`). Apply runs `CheckFence` over `Enumerate`,
   routes the keys through the prefix table, and binds the fenced keyspace in
   the journal. On a resume, Inspect repeats the fence over
   `EnumerateBesideNamespace` and compares with the bound keyspace. Until the
   conversion is done, a key in a deployment namespace also refuses.
2. **sql-schema** (`:291`). Applies the migrations up to the rolled-back set.
3. **closed-boundary** (`:329`). Writes the closed epoch-1 recovery record.
4. **capture-source** (`:399`). Plans the layout and binds the manifest,
   stages each object by digest, and writes the source bundle with
   `recovery.BackupBundle` over the unprefixed source.
5. **convert** (`:630`). Converts the captured keyspace, sets the team budget
   history IDs, writes the converted bundle, and runs
   `recovery.InspectBundleReferences` on the full converted bundle.
6. **install-kv** (`:739`). Imports the converted records into the namespace.
7. **install-files** (`:797`). `blob.UpgradeLayout` with the bound manifest.
8. **proof** (`:834`). Backs up the installed state over
   `EnumerateBesideNamespace` and checks it against the converted bundle.
9. **approve** (`:923`). Opens the recovery record with
   `upgrade:v1.2:` evidence and writes `recovery:authority:v1`.

No step writes `.starport/import` or `.starport/adoption-closure`.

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

A fix needs a change to the blob layout plan (map each referenced file or
asset key to the publication address with the envelope) or a publish step
for each referenced object. Both change blob semantics or the layout manifest, which other
lanes own. This lane did not make the fix. A publish in install-files would
also put objects outside the layout manifest, so `RollbackUpgradeLayout`
could not remove them.

Note: the capture step stages objects with `Publish` on a private filesystem
store, so the convert check passes on a shape that install-files does not
produce. The convert pass is not evidence that the installed files are
readable.

## Acceptance

| # | Item | Result | Evidence |
|---|---|---|---|
| 1 | Run reaches approve with 0 refusals; current is open; CheckBootstrap permits | **not met** | `TestRunV12ReachesApprove` fails at the proof step (blocking defect). Steps 1–7 pass. |
| 2 | Each of the 9 steps survives an exit after the step; a resume gives the same converted digest and approved record | **not tested** | Blocked for steps 7–9. A resume through steps 1–7 does not depend on the proof step, but this lane did not write that test. |
| 3 | A `{starport:` key before capture refuses with no change; an unlisted prefix refuses | **met** | `TestRunV12RefusesNamespacedKey`: a namespaced key added after the fence refuses the resume, and a new run gets `ErrUnknownFingerprint`; the keyspace, SQL row counts, and objects are equal before and after. `TestRunV12RefusesUnlistedPrefix`: the fence refuses with the key digest, and no store changes. `TestConvertRouteV12RefusesByDigest`: unlisted and output-only prefixes refuse by digest. |
| 4 | Rollback before approve: no namespaced key, no receipt, flat objects back, a state that a fingerprint accepts; rollback after approve refuses | **not tested** | A rollback after install-files does not depend on the proof step, but this lane did not write that test. A rollback after approve is blocked. |
| 4b | Team rows as before convert | **not met** | By decision 6, the rollback does not restore `team_budget_origins`. |
| 5 | Run, rollback, Run with a new op ID reaches approve; a resume of the rolled-back op refuses and names `starport upgrade run` | **not met** | The second run cannot reach approve. The message is at `upgrade.go:272`. |
| 6 | Inspect writes nothing | **met** | `TestInspectV12WritesNothing`: the keyspace (every key, value digest, and expiry), the SQL row count of each table, and the object list are equal before and after; the journal root is empty after. `TestRunV12RefusesUnlistedPrefix` runs Inspect and then Run with the same operation ID: the run opens the operation and reaches the fence step. |
| 7 | Finish deletes only matching keys, keeps a changed key; a second call deletes nothing | **not tested** | Finish refuses unless the status is completed, and no run completes. |
| — | Cache keys dropped | **met** | `TestInspectV12WritesNothing` seeds `starport:v1:<id>:cache:seeded`: the plan counts 1 dropped record and no cache output. `TestConvertClassifyV12`. |
| — | Production registry holds exactly the v1.2 path | **met** | `TestProductionRegistryHoldsV12`. |

The proof also requires that the proof bundle's object archive digest equals
the source bundle's. Both archives use portable addresses, but no run has
reached that check, so it is unproven.

## Verification

All commands ran in the worktree with the store variables set.

| Command | Result |
|---|---|
| `go test ./internal/upgrade -run V12 -count=1 -v -timeout 30m` | exit 1: 8 pass, 2 fail (`TestFixtureV12FileBytesReadableAfterLayout`, `TestRunV12ReachesApprove`) |
| same with `-race` | exit 1: 8 pass, 2 fail (the same two), no data race |
| `go test ./internal/upgrade -count=1 -v -timeout 30m` | exit 1: 57 pass, 2 fail (the same two) |
| `go test ./internal/upgrade -count=1 -v -timeout 10m` without `STARPORT_UPGRADE_FIXTURE` | exit 0: 53 pass, 6 skip |
| `go vet ./internal/upgrade/...` | exit 0 |
| `make lint` | exit 0, 0 issues |
| `bash scripts/verify-package-layout.sh` | exit 0 |
| `bash scripts/verify-dependency-direction.sh` | exit 0, 6 passed |
| `bash scripts/verify-doc-links.sh` | exit 0 |
| `go test ./internal/upgrade -count=1 -v -timeout 10m` on HEAD `527c7402`, with no store variables | exit 0: 40 pass, 14 skip |

The store-backed counts above ran before the lint fixes in commit
`527c7402`. Those fixes rename identifiers only (two constants, one local
variable, and one unused method removed). After them, the build, `make lint`,
and the unit tests ran on HEAD. The stores were removed before a second
store-backed run.

CI cannot read the fixture, so the two failing tests skip in CI. A green CI
does not show the blocker.

### Code that no test has executed

`rollback`, `finish`, `inspectApprove`, `applyApprove`, `verifyApprove`, and
the part of `applyProof` after the reference check of the proof bundle have
never executed. The rolled-back resume message has not executed either.

These tests do not depend on the fix, and this lane can write them while
the blocker is fixed:

- an exit after each of steps 1–7, then a resume;
- a rollback after install-files, then the fingerprint check;
- a resume of the rolled-back operation, which names `starport upgrade run`.
## Findings that change the plan

1. **Blocking: v1.2.1 file bytes are unreadable after the layout move.** See
   above. The SU6 layout or the SU4d files converter must put each
   referenced file object at its publication address with the envelope.
2. Rollback does not restore `team_budget_origins` (decision 6).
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
   done (`path_v12.go:243`). This extends decision 3: until the conversion
   is done, the fence Inspect on a resume also runs `Enumerate` through
   `Stores.namespaced`.
