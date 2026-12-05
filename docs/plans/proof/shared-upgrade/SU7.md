# SU7 proof: namespace install, rollback delete, finish delete

Plan: `docs/plans/shared-upgrade-plan.html` (branch `codex/upgrade-design`), task SU7.
Branch: `codex/su7-namespace` from `origin/main` at `2d3b5d77`.

## Fail-before

Not applicable. SU7 adds new code (plan task block: "Fail-before: not applicable").

## Change

New file `internal/storage/upgrade_namespace.go`:

- `UpgradeNamespaceInstall(ctx, ValkeyConfig, claim, []TransferRecord)`. It opens the
  deployment namespace with the existing `OpenImportTarget` and `OpenRecordTransfer`
  (incarnation-bound). It does a read-only server-side comparison of each record first.
  - A complete install (no barrier, and each record equal or already expired) returns
    with no write.
  - Otherwise it calls the existing `Claim` to set the barrier `storage:import:v1`. The
    `Claim` emptiness check enumerates the namespace only, so the unprefixed source keys
    in the same database do not block it.
  - Then it calls the existing `Import` for each absent record and verifies all records.
  - Last, it removes the barrier with a new incarnation-bound compare-and-delete script.
    That script deletes the barrier only when it holds this claim, has no TTL, and no
    activation or reconciliation root exists.
  - A different value or expiry refuses with `ErrUpgradeRecordChanged` and the key named.
- `UpgradeNamespaceRollback(ctx, ValkeyConfig, claim, keys)`. It deletes exactly the
  listed namespaced keys, then the barrier. A barrier that holds another claim refuses
  before any delete.
- `UpgradeNamespaceFinish(ctx, ValkeyConfig, []UpgradeCapturedKey)`. It WATCHes every
  listed unprefixed key and reads all of them. A changed value or type refuses, names the
  key, and deletes nothing. Otherwise it deletes the keys in one MULTI/EXEC. A concurrent
  change after the check aborts the EXEC, so nothing is deleted. That refusal cannot name
  the key, because the server does not report which watched key changed. The check and
  the delete are two unexported steps, `upgradeFinishCheck` and `upgradeFinishDelete`.
  An absent key counts as already deleted,
  so a rerun is safe. A key with the `{starport:` prefix refuses.
- `UpgradeValueSHA256(value)` defines the per-key capture digest: the lowercase hex
  SHA-256 of the value bytes alone. The expiry is not included.

Namespaced keys are formed only by the existing `OpenValkey` prefix (`store.prefix + key`).
The barrier key is the existing `TransferBarrierKey`.

## Acceptance

| Criterion | Status | Evidence |
|---|---|---|
| While the barrier is set, `storage.InspectRecoveryStartup` refuses. | met | `TestUpgradeNamespaceBarrierRefusesStartupUntilInstallCompletes`: after a real partial install (Claim plus one Import), `InspectRecoveryStartup` and `storage.Open` return `ErrImportRestricted`. A different claim refuses with `ErrConflict`. The resumed install passes startup. Also `TestUpgradeNamespaceInstallRefusesDifferentValue/under_the_barrier`. |
| A rerun writes nothing. | met | `TestUpgradeNamespaceRerunWritesNothing`: WATCH on every record key, the barrier, both activation roots, and the source keys. Two reruns, then EXEC is not aborted, and DBSIZE is unchanged. Mutation check: a temporary equal-value `Set` in the rerun path failed this test with "a rerun wrote a watched key". The temporary write was then reverted. |
| Rollback leaves DBSIZE equal to the source count. | met | `TestUpgradeNamespaceRollbackRestoresSourceCount`: after a complete install and after a partial install (barrier plus one key), DBSIZE equals the 3 source keys, and the source values and expiries are unchanged. A repeated rollback deletes 0. |
| Finish refuses a changed unprefixed key. | met | `TestUpgradeNamespaceFinishRefusesChangedKey` (changed value, changed type): the error names the key, 0 deletes, DBSIZE unchanged. `TestUpgradeNamespaceFinishDeletesCapturedSource`: a clean finish deletes only the 3 source keys, and the namespaced records and startup stay intact. A rerun deletes 0. `TestUpgradeNamespaceFinishAbortsOnConcurrentChange`: a write from another connection between the check and the delete aborts the EXEC with `ErrUpgradeRecordChanged`, 0 deletes, DBSIZE unchanged. |

## Commands

Valkey: the CI image `ghcr.io/agentstation/fixtures/valkey@sha256:9acdf6f0…` (7.2.14),
container `su-su7-namespace-valkey` on `127.0.0.1:56394`. The tests select logical
database 12, which no other test uses, and require DBSIZE 0 at start. The fixture
registers its FLUSHDB cleanup only after that check passes, so a failed check never
flushes keys that another test owns.

| Command | Result |
|---|---|
| `TEST_VALKEY_URL=redis://127.0.0.1:56394 go test -count=1 -race -timeout 5m ./internal/storage -run UpgradeNamespace -v` | exit 0; 10 tests, 17 subtests, 27 PASS |
| `TEST_VALKEY_URL=redis://127.0.0.1:56394 go test -count=1 -timeout 10m ./internal/storage` | exit 0 |
| `go vet ./internal/storage` | exit 0 |
| `make lint` | exit 0, 0 issues |
| `bash scripts/verify-package-layout.sh` | exit 0 |
| `bash scripts/verify-dependency-direction.sh` | exit 0 (6 passed) |
| `bash scripts/verify-doc-links.sh` | exit 0 |

All Go commands ran with `GOTOOLCHAIN=go1.27.4 GOWORK=off`.

## Notes for the lead

- No CI step runs `-run UpgradeNamespace` with `TEST_VALKEY_URL` today. The tests skip
  as UNVERIFIED without it. A CI step that sets `TEST_VALKEY_URL` is needed (lead-owned).
- The per-key capture digest is a seam with SU2 and SU5. `recovery.BackupBundle` records
  one digest for the whole KV file, not one for each record. SU5 must compute
  `storage.UpgradeValueSHA256` for each source record from the source bundle and keep
  the `(key, digest)` list in the journal for `finish`.
- The install takes the barrier claim from the caller, as `RecordTransfer` does. SU5
  must pass the same claim bytes (at most 4096) on each resume and to rollback. An
  operation-bound value, such as the operation ID plus the converted bundle digest, fits.
- Rollback takes the claim and refuses a barrier that holds another claim. This is
  stricter than "the barrier if present", and it keeps a rollback from releasing
  another import.
- The Valkey client name is fixed to `starport` (`internal/storage/valkey_connection.go:87`).
  These three functions open their own connections from `ValkeyConfig`, so the SU2 fence
  cannot tell them from a v1.2.1 client by name. The fix is outside the SU7 files.
- Finish is not bound to a backend incarnation and does no primary-role check. Install
  and rollback are bound through `OpenRecordTransfer`.
- Install verification accepts a record that is absent because its expiry has passed.
  The existing `Import` skips such a record, and `Expired` counts it. Thus the installed
  set can be smaller than the converted bundle, and the SU5 proof step must allow for it.
