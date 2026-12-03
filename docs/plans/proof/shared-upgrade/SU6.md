# SU6 proof: object store layout adoption

Status: stopped at the step 1 gate. `UpgradeLayout`,
`RemoveUpgradeLayout`, and `FinishUpgradeLayout` are not written.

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
