# SU6 proof: object store layout adoption

Status: done. The layout upgrade is a reversible move:
`PlanUpgradeLayout`, `UpgradeLayout`, and `RollbackUpgradeLayout` in
`internal/blob/upgrade_layout.go`. It moves each v1.2.1 object to the
publication address that the current runtime reads with `ReadPublished` and
`StatPublished`. Each criterion of the lead decision and of the SU6 fix brief
is met (see "Acceptance").

The first version of the move (`859890b0`) copied each flat object to
`objects/<address>` with no envelope. No current runtime reader reads that
namespace for a file or a job asset, so every v1.2.1 file read as not found
after the move. SU5 found the defect. The section "SU6 fix: the publication
address" records the fix and its fail-before evidence. The Step 1 gate below
ran before the fix, and its result does not depend on the address.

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
   (Superseded by the SU6 fix below: the upgrade maps each name with
   `blobAddress(retainedDir, name)`, not `legacyBlobAddress`.)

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
  because an empty configured prefix is legal. (Superseded by the SU6 fix
  below: each copy is now a live publication, `SPBLOB1L` plus the original
  bytes, and rollback restores the original from the payload after the
  envelope.)
- No existing check changes. `walkObjects`, `verifyPopulatedContents`,
  `checkPopulatedLayout`, and the open probe are unchanged.
- `internal/blob` does not import the journal. The caller (SU5) persists the
  manifest before the first delete.
- There is no `FinishUpgradeLayout`. After `approve`, the move is final, and
  `finish` has nothing to do in the object store. `RollbackUpgradeLayout` is
  supported only before `approve`, because after it the runtime writes
  portable objects that no manifest describes.

## SU6 fix: the publication address

### The defect

v1.2.1 wrote each file and job asset with `Put` at its flat key. The current
runtime reads each file and job asset with `ReadPublished` or
`StatPublished` (`internal/files/service.go:331`, `internal/files/output.go:159`,
`internal/files/recovery.go:72`, `internal/jobs/asset.go:147`,
`internal/jobs/native_publication.go:19`,
`internal/jobs/provider_publication.go:80`,
`internal/jobs/recovery_validation.go:50,67`). `ReadPublished(key)` reads
`retained-v1/<h[0:2]>/<h[2:4]>/<h>` with `h = sha256(key)` and requires the
`SPBLOB1L` envelope. `StatPublished` requires the user metadata
`starport-retained: live-v1` (`liveObjectMetadata` in
`internal/blob/publication.go:18`; the fix brief writes the value as `live`,
but the constant is `live-v1`). The first move copied each object to
`objects/<h…>` with no envelope, so each v1.2.1 file read as not found.

### Fail-before

The new test `TestUpgradeLayoutReadsPublishedFixture` plans and moves the
fixture, then reads each key with `ReadPublished` and `StatPublished` on a new
handle. On `859890b0` (the test file changed, the code unchanged):

```sh
TEST_BLOB_S3_ENDPOINT=http://127.0.0.1:7973 GOTOOLCHAIN=go1.27.4 GOWORK=off \
  go test ./internal/blob -run '^TestUpgradeLayoutReadsPublishedFixture$' -count=1 -timeout 5m
```

Exit 1:

```text
--- FAIL: TestUpgradeLayoutReadsPublishedFixture (0.09s)
    upgrade_layout_test.go:93:
        Error:      Received unexpected error:
                    blob: object not found
        Messages:   38e74e2eedff4a05bca3d39947e84712
FAIL	github.com/agentstation/starport/internal/blob	0.385s
```

After the fix, the same command passes with exit 0.

### The mapping: v1.2.1 wrote only flat names

Evidence from the v1.2.1 source:

- `git show v1.2.1:internal/blob/key.go`: `ValidateKey` refuses a key that
  holds `/` or `\`, and allows only `[0-9A-Za-z._-]`.
- `git show v1.2.1:internal/blob/objectstore.go`: `Put` (line 117) validates
  the key and uploads to `objectKey(key)` (line 104: the configured prefix,
  `/`, and the key) with no metadata and no content type. v1.2.1 has no
  `Publish`, no `retained-v1` namespace, and no layout receipt
  (`git ls-tree v1.2.1 internal/blob/` lists only `blob.go`, `filesystem.go`,
  `key.go`, and `objectstore.go`).
- The only v1.2.1 writers are `files.Service` (`internal/files/service.go:223`,
  key `newBlobKey()` at line 477) and `jobs.Service.collect`
  (`internal/jobs/asset.go:77`, key `newAssetKey()` at line 241). Both keys
  are the hex of a random UUID: 32 hex characters.
- `git diff v1.2.1 HEAD -- internal/blob/key.go` is empty, so each v1.2.1 key
  is a valid current key.

So v1.2.1 could not write a name under `retained-v1/`. The new mapping is
`upgradeLayoutAddress(name)`: `ValidateKey(name)`, then
`blobAddress(retainedDir, name)`. A name with a separator, which includes each
`retained-v1/` name, refuses in `PlanUpgradeLayout` with the quoted name and
`ErrInvalidKey`. The upgrade no longer calls `legacyBlobAddress`; the legacy
snapshot still uses it, unchanged.

## API (`internal/blob/upgrade_layout.go`)

| Symbol | Line | Contract |
|---|---|---|
| `ErrUpgradeLayoutConflict` | 23 | Refusal when the store differs from the manifest. The error names the object. |
| `UpgradeLayoutObject` | 34 | `{Name, Address string; Publication bool; Size int64; SHA256 string}`, JSON `name`, `address`, `publication`, `size`, `sha256`. `Address` is the retained address of `Name`. `Publication` is true. `Size` and `SHA256` describe the payload (the original bytes). |
| `UpgradeLayoutManifest` | 48 | `Objects` sorted by unique name, and `SHA256`, the digest of the canonical JSON of `Objects`, which covers each field. |
| `PlanUpgradeLayout(ctx, store)` | 66 | Read only. Refuses a prefix that already holds the receipt. Maps each flat name with `upgradeLayoutAddress` (line 303). Refuses any other name, with the name in the error. Reads each original for its size and SHA-256. On a resume, the caller passes the persisted manifest and does not plan again. |
| `UpgradeLayout(ctx, store, manifest)` | 119 | Checks the manifest (digest, order, address, `Publication`, size, digest form). Before the receipt exists, refuses a listed name that is not a manifest original or publication. For each object with no publication: streams the original into a conditional upload (`IfNoneMatch: *`) of `SPBLOB1L` + payload with `starport-retained: live-v1`, which is the object that `Publish` writes. The stream fails the upload when the original differs from the manifest, so no object appears. Then verifies each publication (line 343): the live metadata, the envelope, and the payload size and SHA-256. Any other object at the address refuses. Writes the receipt with `IfNoneMatch: *`. Then checks every present original against the manifest, and only then deletes each with `IfMatch` on its observed ETag. |
| `RollbackUpgradeLayout(ctx, store, manifest)` | 181 | For each absent original, streams the publication payload (envelope removed) into a conditional upload at the flat name, with no metadata, and verifies it. An original with other bytes refuses. Checks every present publication against the manifest (a non-publication refuses). Deletes the receipt first, then each publication at its observed ETag. Deletes nothing else. The doc comment states why deleting retained objects is safe here: no runtime has opened the prefix with the receipt before approval, so no record refers to a publication that the upgrade did not create. |

Helpers: `upgradeLayoutState` (line 343) reads an original (plain) or a
publication (`openUpgradePublication`, line 375). `publishUpgradeLayout`
(line 391) and `restoreUpgradeLayout` (line 409) share `createUpgradeLayout`
(line 429), the conditional upload through the stable uploader, so a large
object uses multipart upload and appears whole or not at all.
`upgradeLayoutReader` (line 443) fails the read at the end of a stream whose
size or SHA-256 differs from the manifest.

The final manifest JSON shape, for the fixture:

```json
{
  "objects": [
    {
      "name": "38e74e2eedff4a05bca3d39947e84712",
      "address": "retained-v1/69/62/6962ac136b7f08e6d86f9d60b1cecdb28f58525f53b10288cf98bff566eea012",
      "publication": true,
      "size": 910,
      "sha256": "d07849037f3cb7b37ec2a70713814af6d36e2f60fb120c6932286ecded497afa"
    }
  ],
  "sha256": "<SHA-256 of the canonical JSON of objects>"
}
```

The other fixture objects follow the same form (308, 24, and 26 bytes).

## Acceptance

All tests are in `internal/blob/upgrade_layout_test.go`. They use the 4
fixture objects, committed as `internal/blob/testdata/upgrade-layout/`
(byte-equal copies of
`/tmp/starport-defects/su/fixture-v121/objects/data`; SHA-256 values equal
`objects.jsonl`; no secret and no host name). Each test seeds v1.2.1 objects
with a raw S3 `PutObject` (plain bytes, no metadata), never with `Publish`.
Each MinIO test uses a new versioned bucket and the prefix `deployment` (the
`snapshotObjects` helper). Each read-back check (`checkUpgradedReads`) opens a
new handle and reads each key with `ReadPublished` and `StatPublished`, never
`Get`. Crash cases use a test-only client middleware (`stopUpgradeLayout`)
that stops before the Nth `PutObject`, `DeleteObject`, or
`CompleteMultipartUpload`. Production code has no hook.

| Criterion | Result | Evidence |
|---|---|---|
| After the move, `ReadPublished` returns the original payload and `StatPublished` its size, for each key | met | `TestUpgradeLayoutReadsPublishedFixture` (fail-before above); also `checkUpgradedReads` in each move test. |
| After `UpgradeLayout`, only the publications and the receipt remain | met | `TestUpgradeLayoutMovesFixture`: the current listing equals the 4 retained addresses, each `SPBLOB1L` + payload with `live-v1` metadata, plus `.starport/layout`. |
| `Backup` and the populated restore claim pass | met | `TestUpgradeLayoutMovesFixture`: `capturePopulated` runs `Backup` (4 objects, 0 retired) and `ObservePopulatedControls`, then `ClaimPopulated` returns nil. |
| A `retained-v1/` name refuses in the plan | met | `TestUpgradeLayoutPlanRefusesRetainedName`: the quoted name and `ErrInvalidKey`. |
| A foreign name refuses in the plan | met | `TestUpgradeLayoutRefusesForeignObject`. |
| A second `UpgradeLayout` changes nothing | met | `TestUpgradeLayoutMovesFixture`: the version listing is equal before and after. The same check runs after each crash resume. |
| Rerun after a crash before the receipt, after the receipt, and after some deletes | met | `TestUpgradeLayoutResumesAfterStop`, 4 subtests: after half the publications, before the receipt (all 4 publications made), after the receipt (no delete yet), after half the deletes. Each resume completes, reads pass, and a third call changes nothing. |
| A corrupt or missing envelope at the address refuses | met | `TestUpgradeLayoutRefusesChangedPublication`, 7 subtests: no envelope, no metadata, retired marker, wrong envelope, short object, other payload, retired metadata. Each refuses with `ErrUpgradeLayoutConflict` and the address, writes no receipt, deletes no original, and changes no version. A rollback refuses too. |
| An original that changed after the plan refuses, and no publication appears | met | `TestUpgradeLayoutRefusesChangedOriginal` (single part) and `TestUpgradeLayoutMovesMultipartObject` (a 7.5 MB multipart object). |
| Multipart move and rollback | met | `TestUpgradeLayoutMovesMultipartObject`: a stop before `CompleteMultipartUpload` leaves no publication and a rerun completes; move, `ReadPublished`, rollback to the plain original. |
| Rollback restores byte-identical plain originals and removes each publication and the receipt | met | `TestUpgradeLayoutRollback`: the listing equals the 4 flat names with their digests and no metadata; a raw `GetObject` of each returns the original bytes and empty metadata; `checkPopulatedLayout` refuses again; a second rollback changes nothing. |
| Rollback rerun after a partial rollback | met | `TestUpgradeLayoutRollbackResumesAfterStop`, 3 subtests: after half the originals, after the receipt delete, after half the publication deletes. `TestUpgradeLayoutRollbackBeforeCompletion`: rollback after an upgrade that stopped after half the deletes. |
| Re-upgrade after rollback and a new v1.2.1 write | met | `TestUpgradeLayoutAfterRollbackAndNewWrite`: 5 objects, new manifest digest, all 5 read with `ReadPublished`, `Backup` passes. |
| The manifest refuses each altered field | met | `TestUpgradeLayoutRefusesAlteredManifest` (no MinIO): each change recomputes the digest, so `check` refuses the object itself: negative size, `objects/` address, other address, `Publication` false, `retained-v1/` name, invalid digest, duplicate object; and a wrong manifest digest. |
| Fail-before on the unmoved fixture: `ErrLayoutMigrationRequired` | met | `TestUpgradeLayoutFailBeforeOnFixture`: `checkPopulatedLayout`, `ReadPublished`, and `StatPublished` on a new handle. |
| No existing check changes | met | The fix changes only `upgrade_layout.go`, its test, and this file. |

`TestUpgradeLayoutRefusesObjectOutsideManifest` and
`TestUpgradeLayoutPlanRefusesPortablePrefix` are unchanged.

## No v1.3 runtime path deletes an unknown name

By reading every caller. Only `internal/blob` imports the S3 client in
non-test code. The `blob.Store` interface (`internal/blob/blob.go:45`) has no
list method, so no other package can list the prefix.

| Path | File:line | Lists | Deletes | Can it delete a flat v1.2.1 name? |
|---|---|---|---|---|
| `ObjectStore.Delete` (mutable bytes) | `internal/blob/objectstore.go:196`, call at `:206` | no | the hashed address `blobAddress(objectsDir, key)` of one logical key | no |
| `ObjectStore.Retire` (file retention, job assets) | `internal/blob/objectstore_publication.go:45`; callers `internal/files/service.go:539`, `internal/jobs/asset.go:250`, `internal/jobs/native_asset.go:71`, `:75`, `internal/jobs/native_receipt.go:193`, `internal/jobs/admin_receipt.go:33` | no | none; it writes a retirement marker at `blobAddress(retainedDir, key)` | no |
| Activation condition probe | `internal/blob/activation_probe.go:17`, delete at `:30` | no | only its own random `objects/…/activation-probe-*` address | no |
| Populated claim control retire | `internal/blob/populated_claim.go:446`, delete at `:454` | no | only the control keys it names, with `IfMatch` | no |
| Open probe | `internal/blob/objectstore_layout.go:42`, list at `:51` | yes (1 key) | no | no |
| Backup walk | `internal/blob/snapshot.go:231`, list at `:232` | yes | no; it refuses an unknown name | no |
| Populated claim listing | `internal/blob/populated_claim.go:380`, list at `:381` | yes | no; it refuses an unknown name | no |
| Restore import claim | `internal/blob/snapshot_restore.go:131`, list at `:137` | yes | no; a populated target refuses | no |
| Restore content check | `internal/blob/snapshot_restore.go:236`, list at `:237` | yes | no | no |

The only code that lists the prefix and deletes is `UpgradeLayout` and
`RollbackUpgradeLayout`, which delete only manifest names, manifest
publications, and the receipt.

## Commands

Environment: MinIO built with `scripts/build-recovery-object-store.sh`
(`github.com/minio/minio@v0.0.0-20250907161309-07c3a429bfed`), on
`127.0.0.1:7973` (console `7974`), CI test credentials. `GOTOOLCHAIN=go1.27.4
GOWORK=off`.

| Command | Result |
|---|---|
| `TEST_BLOB_S3_ENDPOINT=http://127.0.0.1:7973 go test ./internal/blob -run '^TestUpgradeLayoutReadsPublishedFixture$' -count=1 -timeout 5m` on `859890b0` | fail, exit 1 (fail-before above) |
| `TEST_BLOB_S3_ENDPOINT=http://127.0.0.1:7973 go test ./internal/blob -run 'UpgradeLayout' -count=1 -v -timeout 10m` | pass, exit 0: 16 tests and 22 subtests (38 pass, 0 skip) |
| `TEST_BLOB_S3_ENDPOINT=http://127.0.0.1:7973 go test -json ./internal/blob -count=1 -timeout 20m` | pass, exit 0: 272 pass, 0 fail, 0 skip |
| `TEST_BLOB_S3_ENDPOINT=http://127.0.0.1:7973 go test -json -race ./internal/blob -count=1 -timeout 20m` | pass, exit 0: 272 pass, 0 fail, 0 skip, no data race |
| `go test -json ./internal/blob -count=1 -timeout 20m` (no store variables) | pass, exit 0: 171 pass, 93 skip (the MinIO tests skip) |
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
   delete cannot describe the moved objects. A manifest persisted by the
   first version of the move (`objects/` address, no `publication` field)
   fails the manifest check; plan again, which is possible only before the
   first `UpgradeLayout`.
2. After the move, `Get(name)` returns `ErrNotFound`: the bytes are a
   publication, read with `ReadPublished`. SU5's
   `TestFixtureV12FileBytesReadableAfterLayout`
   (`internal/upgrade/fixture_test.go:433`) asserts that `Get` still reads
   each object. That assertion must go; its `ReadPublished` assertion now
   passes.
3. The publication metadata value is `live-v1`, not `live`.
4. `UpgradeLayout` writes the receipt before it deletes the originals. A
   crash between the two leaves a prefix that the current runtime can open
   but that `backup create` refuses. SU5 must complete `UpgradeLayout` before
   `proof`.
5. `RollbackUpgradeLayout` deletes only the receipt and the manifest
   publications. If a step between `run` and `rollback` writes other objects
   under the prefix, SU5 owns their removal. An object at a publication
   address that is not the manifest publication blocks both the move and the
   rollback with `ErrUpgradeLayoutConflict`; the operator must inspect it.
6. SU5's `stageObjects` and `copyObject` (`internal/upgrade/path_v12.go:496`,
   `:536`) read only `Name`, `Size`, and `SHA256`, whose meaning does not
   change. They need no change. `layoutManifest`, `applyInstallFiles`, and
   the rollback (`path_v12.go:432`, `:814`, `:1012`) pass the manifest
   through unchanged and need no change.
7. `Stores.layoutReceipt` (`internal/upgrade/stores.go:146`) matches the
   plan refusal text `already uses the portable layout`. The text does not
   change. A prefix with a `retained-v1/` name and no receipt now refuses in
   the plan with `ErrInvalidKey`; `layoutReceipt` reports that as an error,
   not as a receipt, which is correct.
8. SU5's proof record (`docs/plans/proof/shared-upgrade/SU5.md`, from line
   104) states that the move writes the mutable `objects/` address with no
   envelope. That statement describes `859890b0` and must change to the
   retained publication address.
