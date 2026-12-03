# SU6 proof: object store layout adoption

Status: done. The layout upgrade is a reversible move:
`PlanUpgradeLayout`, `UpgradeLayout`, and `RollbackUpgradeLayout` in
`internal/blob/upgrade_layout.go`. Each criterion of the lead decision is met
(see "Acceptance").

## Step 1 gate

The lane brief requires this test before `UpgradeLayout`: do the current
store checks accept a prefix that holds the layout receipt plus the leftover
flat v1.2.1 objects? If a check refuses, the lane stops and reports. The lane
does not change the checks.

### Environment

- Worktree `.worktrees/su6-layout`, branch `codex/su6-layout`, from
  origin/main `dd4b383f`.
- MinIO `github.com/minio/minio@v0.0.0-20250907161309-07c3a429bfed`, built
  with `scripts/build-recovery-object-store.sh`, on `127.0.0.1:59021`.
  Credentials are the CI test values.
- Objects: the 4 fixture objects in
  `/tmp/starport-defects/su/fixture-v121/objects/data` (910, 308, 24, and
  26 bytes).

### Probe

A temporary test in `internal/blob` (not committed). It uses the existing
`snapshotObjects` helper (versioned bucket, prefix `deployment`). It:

1. Puts each fixture object at its flat v1.2.1 name.
2. Puts a copy of each object at `legacyBlobAddress(name)`. This is the state
   that `UpgradeLayout` makes with "copy, do not move".
3. Calls `checkPopulatedLayout` before the receipt.
4. Puts `.starport/layout` = `starport-blob-sha256-v1\n` with `IfNoneMatch`.
5. Opens a new `ObjectStore` on the same prefix, then calls `probeLayout`
   (the open probe), `checkPopulatedLayout`, `EnsurePublicationReady`, `Get`
   for each logical key, and `Backup` (the blob step of `backup create`,
   `internal/recovery/bundle.go:147`).

### Command and output

```sh
TEST_BLOB_S3_ENDPOINT=http://127.0.0.1:59021 GOTOOLCHAIN=go1.27.4 GOWORK=off \
  go test -count=1 -timeout 3m -run '^TestSU6GateProbe$' -v ./internal/blob
```

Exit 0 (the probe logs results and asserts only its setup).

```text
before receipt: checkPopulatedLayout = blob: existing objects require explicit layout migration
probeLayout (open probe) = <nil>
checkPopulatedLayout = <nil>
EnsurePublicationReady = <nil>
Get(38e74e2eedff4a05bca3d39947e84712) = 910 bytes
Get(78e06f7777594651ab1d738997c6e92c) = 308 bytes
Get(b1383fc3faf44c86bbe012ebb06f2c79) = 24 bytes
Get(e702dc55fb9a42b5844fb48fbe1795d7) = 26 bytes
Backup (backup create blob inspection) = {Format: Size:0 SHA256: Objects:0 Retired:0}, err = blob: backup found an unsupported object address
```

### Result

| Check | Result |
|---|---|
| Fail-before: `checkPopulatedLayout` on the fixture prefix with no receipt | `ErrLayoutMigrationRequired` (as the brief expects) |
| Open probe `probeLayout` | accepts |
| `checkPopulatedLayout` | accepts |
| `EnsurePublicationReady` | accepts |
| `Get` at each logical key | accepts, sizes match |
| `Backup` (`backup create`) | **refuses**: `blob: backup found an unsupported object address` |

The gate fails. The cause is in `ObjectStore.walkObjects`
(`internal/blob/snapshot.go:243-256`): with `legacy=false` it skips only the
control objects and refuses each name that `validBlobAddress` rejects. A flat
32-hex name is not a portable address.

By code reading (not run), the in-place populated restore claim also refuses
this prefix. `verifyPopulatedContents`
(`internal/blob/populated_claim.go:313-315`) returns
`ErrPopulatedContentsChanged` for each listed name that `validBlobAddress`
rejects.

## Findings that change the plan

1. "Copy, do not move" and the current `backup create` check conflict.
   Between `UpgradeLayout` and `FinishUpgradeLayout`, the prefix holds the
   receipt and the flat originals. In that window, `backup create` and the
   in-place populated restore claim refuse the prefix. The Invariants section
   says the upgrade runs the normal capture check on the live upgraded
   stores. That check cannot pass before `finish`.
2. The lead must choose one design. This lane cannot choose, because each
   choice changes a check that the brief says not to change, or changes
   another task's sequence:
   - Run the live-store capture proof only after `finish`, and state that
     no `backup create` can run between `run` and `finish`.
   - Move the flat originals out of the deployment prefix (for example to a
     sibling rollback prefix) instead of leaving them in place. Then
     rollback must copy them back before v1.2.1 starts.
   - Teach `walkObjects` and `verifyPopulatedContents` to skip a flat name
     that has a matching portable copy while an upgrade record is open.
     This changes the backup check, and it is a compatibility path in the
     gateway runtime.
3. The fixture holds only live file objects at flat 32-hex names. It has no
   `retained/` names. `legacyBlobAddress` maps all 4 names without error.

## Lead decision on the gate

The gate showed that `blob.Backup` (`backup create`) and the populated
restore claim refuse a prefix that holds the layout receipt plus the flat
v1.2.1 originals. The plan's `proof` step runs the unchanged normal capture
on the live stores before `approve` (plan Invariant 1). Thus no flat
original can stay in the live prefix at `proof` time. The lead decision
overrides "copy, do not move" in the SU6 lane brief:

- The upgrade moves each object and keeps rollback. `blobAddress` hashes the
  key, so a copy cannot give back its flat name. The upgrade carries a
  manifest. Each copy has the same bytes as its original, so rollback
  restores each flat original from its copy. There is no sibling prefix,
  because an empty configured prefix is legal.
- No existing check changes. `walkObjects`, `verifyPopulatedContents`,
  `checkPopulatedLayout`, and the open probe are unchanged.
- `internal/blob` does not import the journal. The caller (SU5) persists the
  manifest before the first delete.
- There is no `FinishUpgradeLayout`. After `approve`, the move is final, and
  `finish` has nothing to do in the object store. `RollbackUpgradeLayout` is
  supported only before `approve`, because after it the runtime writes
  portable objects that no manifest describes.

## API (`internal/blob/upgrade_layout.go`)

| Symbol | Line | Contract |
|---|---|---|
| `ErrUpgradeLayoutConflict` | 22 | Refusal when the store differs from the manifest. The error names the object. |
| `UpgradeLayoutObject` | 30 | `{Name, Address string; Size int64; SHA256 string}`, JSON `name`, `address`, `size`, `sha256`. |
| `UpgradeLayoutManifest` | 43 | `Objects` sorted by unique name, and `SHA256`, the digest of the canonical JSON of `Objects`. |
| `PlanUpgradeLayout(ctx, store)` | 60 | Read only. Refuses a prefix that already holds the receipt. Maps each name with the existing `legacyBlobAddress` (flat names and `retained-v1/` names). Refuses any other name, with the name in the error. Reads each object for its size and SHA-256. On a resume, the caller passes the persisted manifest and does not plan again (doc comment). |
| `UpgradeLayout(ctx, store, manifest)` | 109 | Checks the manifest (digest, order, address mapping). Before the receipt exists, refuses a listed name that is not a manifest original or copy. For each object: copies the original to its address if the copy is absent (`IfNoneMatch: *`, same content type and user metadata), then verifies the size and digest of the copy. A copy with other bytes refuses. Writes the receipt with `IfNoneMatch: *`. Then checks every present original against the manifest, and only then deletes each with `IfMatch` on its observed ETag. |
| `RollbackUpgradeLayout(ctx, store, manifest)` | 164 | For each object whose original is absent, copies it back from its address and verifies the digest. An original with other bytes refuses. Checks every present copy against the manifest before it deletes any. Deletes the receipt first (so an interrupted rollback leaves a prefix that the v1.3 runtime refuses to open), then the manifest copies, each with `IfMatch`. Deletes nothing else. |

The objects that `PlanUpgradeLayout` reads are hashed while they stream. The
copy streams through the existing stable uploader, so a large object uses
multipart upload, as `importObject` does.

## Acceptance

All tests are in `internal/blob/upgrade_layout_test.go`. They use the 4
fixture objects, committed as `internal/blob/testdata/upgrade-layout/`
(byte-equal copies of
`/tmp/starport-defects/su/fixture-v121/objects/data`; SHA-256 values equal
`objects.jsonl`; no secret and no host name). Each MinIO test uses a new
versioned bucket and the prefix `deployment` (the `snapshotObjects` helper).
Crash cases use a test-only client middleware (`stopUpgradeLayout`) that
stops before the Nth `PutObject` or `DeleteObject`. Production code has no
hook.

| Criterion | Result | Evidence |
|---|---|---|
| After `UpgradeLayout`, only portable addresses and the receipt remain | met | `TestUpgradeLayoutMovesFixture`: the current listing equals the 4 addresses plus `.starport/layout`, with equal sizes and digests. |
| `checkPopulatedLayout` returns nil, and each object reads back at its logical key | met | `TestUpgradeLayoutMovesFixture` (`checkUpgradedReads` on a new handle). |
| `Backup` and the populated restore claim pass | met | `TestUpgradeLayoutMovesFixture`: `capturePopulated` runs `Backup` (4 objects, 0 retired) and `ObservePopulatedControls`, then `ClaimPopulated` returns nil. Both ran. |
| A foreign object name refuses in `PlanUpgradeLayout` | met | `TestUpgradeLayoutRefusesForeignObject`: `notes/readme.txt` refuses with the quoted name and `ErrInvalidKey`. |
| A second `UpgradeLayout` changes nothing | met | `TestUpgradeLayoutMovesFixture`: the version listing (every version, delete marker, and current digest) is equal before and after. The same check runs after each crash resume. |
| Crash after half the copies, after the receipt, after half the deletes; each resume completes | met | `TestUpgradeLayoutResumesAfterStop` (3 subtests): each stop returns the injected error, the state is incomplete, the resume on a new handle gives the complete listing, reads pass, and a third call changes nothing. |
| After `RollbackUpgradeLayout`, exactly the 4 flat objects remain with their original digests, and no receipt | met | `TestUpgradeLayoutRollback`: the current listing equals the 4 flat names with equal digests. A flat `GetObject` of each returns the original bytes. `checkPopulatedLayout` refuses again. A second rollback changes nothing. |
| A crash in the middle of a rollback resumes | met | `TestUpgradeLayoutRollbackResumesAfterStop` (3 subtests: after half the copy-backs, after the receipt delete, after half the copy deletes). `TestUpgradeLayoutRollbackBeforeCompletion`: rollback after an upgrade that stopped after half the deletes. |
| Re-upgrade after rollback and a new v1.2.1 write | met | `TestUpgradeLayoutAfterRollbackAndNewWrite`: a fifth flat object, a new plan of 5 objects with a new digest, upgrade, all 5 read back, `Backup` passes. |
| Fail-before: `ErrLayoutMigrationRequired` on the fixture prefix | met | `TestUpgradeLayoutFailBeforeOnFixture`: `checkPopulatedLayout` and `Get` on a new handle both return `ErrLayoutMigrationRequired`. Also the gate output above. |
| No existing check changes | met | `git diff 3264352a -- internal/blob` adds only `upgrade_layout.go`, its test, and testdata. |

Additional refusal tests: `TestUpgradeLayoutRefusesObjectOutsideManifest`
(a flat object written after the plan refuses and changes nothing),
`TestUpgradeLayoutRefusesChangedCopy` (a copy with other bytes refuses, no
receipt, no original deleted), `TestUpgradeLayoutRefusesAlteredManifest`
(digest, size, address, and order changes refuse; runs without MinIO),
`TestUpgradeLayoutPlanRefusesPortablePrefix`.

## No v1.3 runtime path deletes an unknown name

By reading every caller. Only `internal/blob` imports the S3 client in
non-test code (a search of `internal` and `cmd` for
`aws-sdk-go-v2/service/s3` outside `_test.go` finds no other package). The
`blob.Store` interface (`internal/blob/blob.go:45`) has no list method, so no
other package can list the prefix.

| Path | File:line | Lists | Deletes | Can it delete a flat v1.2.1 name? |
|---|---|---|---|---|
| `ObjectStore.Delete` (file and asset bytes) | `internal/blob/objectstore.go:196`, call at `:206` | no | the hashed address `blobAddress(objectsDir, key)` of one logical key | no |
| `ObjectStore.Retire` (file retention, job assets) | `internal/blob/objectstore_publication.go:45`; callers `internal/files/service.go:539`, `internal/jobs/asset.go:250`, `internal/jobs/native_asset.go:71`, `:75`, `internal/jobs/native_receipt.go:193`, `internal/jobs/admin_receipt.go:33` | no | none; it writes a retirement marker at `blobAddress(retainedDir, key)` | no |
| Activation condition probe | `internal/blob/activation_probe.go:17`, delete at `:30` | no | only its own random `objects/…/activation-probe-*` address | no |
| Populated claim control retire | `internal/blob/populated_claim.go:446`, delete at `:454` | no | only the control keys it names, with `IfMatch` | no |
| Open probe | `internal/blob/objectstore_layout.go:42`, list at `:51` | yes (1 key) | no | no |
| Backup walk | `internal/blob/snapshot.go:231`, list at `:232` | yes | no; it refuses an unknown name | no |
| Populated claim listing | `internal/blob/populated_claim.go:380`, list at `:381` | yes | no; it refuses an unknown name | no |
| Restore import claim | `internal/blob/snapshot_restore.go:131`, list at `:137` | yes | no; a populated target refuses | no |
| Restore content check | `internal/blob/snapshot_restore.go:236`, list at `:237` | yes | no | no |

Retention and orphan cleanup reach the bytes only through `Delete` and
`Retire` by logical key. The only code that lists the prefix and deletes is
the new `UpgradeLayout` and `RollbackUpgradeLayout`, which delete only
manifest names and the receipt.

## Commands

Environment: MinIO built with `scripts/build-recovery-object-store.sh`
(`github.com/minio/minio@v0.0.0-20250907161309-07c3a429bfed`), on
`127.0.0.1:59021` (console `59022`), CI test credentials. `GOTOOLCHAIN=go1.27.4
GOWORK=off`.

| Command | Result |
|---|---|
| `TEST_BLOB_S3_ENDPOINT=http://127.0.0.1:59021 go test -count=1 -timeout 5m -run 'UpgradeLayout' -v ./internal/blob` | pass, exit 0: 12 tests and 10 subtests (22 pass, 0 skip) |
| `TEST_BLOB_S3_ENDPOINT=http://127.0.0.1:59021 go test -count=1 -timeout 10m ./internal/blob` | pass, exit 0: 256 pass, 0 fail, 0 skip |
| `go test -count=1 -timeout 10m ./internal/blob` (no MinIO) | pass, exit 0: 166 pass, 82 skip (the MinIO tests skip) |
| `go vet ./internal/blob` | pass, exit 0 |
| `make lint` | pass, exit 0, `0 issues.` |
| `bash scripts/verify-package-layout.sh` | pass, exit 0 |
| `bash scripts/verify-dependency-direction.sh` | pass, exit 0, 6 passed, 0 failed |
| `bash scripts/verify-doc-links.sh` | pass, exit 0 |

MinIO is stopped and its data is removed after the run.

## Findings for SU5, SU9, and SU12

1. SU5 must persist the manifest from `PlanUpgradeLayout` in the journal
   before the first call to `UpgradeLayout`, and pass the persisted manifest
   on each resume and to `RollbackUpgradeLayout`. A new plan after the first
   delete cannot describe the moved objects.
2. `UpgradeLayout` writes the receipt before it deletes the originals. A
   crash between the two leaves a prefix that the v1.3 runtime can open but
   that `backup create` refuses. SU5 must complete `UpgradeLayout` before
   `proof`.
3. `RollbackUpgradeLayout` deletes only the receipt and the manifest copies.
   If a step between `run` and `rollback` writes other objects under the
   prefix (for example the activation probe, which removes its own object,
   or a populated claim, which writes `.starport/import` and
   `.starport/adoption-closure`), SU5 owns their removal. The `proof` step
   runs only `Backup`, which writes nothing to the prefix.
4. The fixture holds only flat live objects, no `retained-v1/` names. The
   `retained-v1/` mapping is the existing `legacyBlobAddress` rule, and the
   copy keeps the user metadata that the populated claim reads, but no
   fixture object exercises it.
