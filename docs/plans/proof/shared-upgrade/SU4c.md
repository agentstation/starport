# SU4c proof: jobs, batches, and outstanding-job slots

Lane SU4c converts three v1.2.1 prefixes to the current schemas:

| Input prefix | v1.2.1 form | Converter | Output prefixes |
|---|---|---|---|
| `jobs:v1:account:` | job JSON, schema 1 | `jobs.UpgradeJobs` | `jobs:v1:account:`, schema 6 |
| `batches:v1:account:` | batch JSON, schema 1 | `jobs.UpgradeBatches` | `batches:v1:account:`, schema 5 |
| `limits:v1:outstanding_jobs:` | plain decimal integer | `jobslots.UpgradeOutstandingJobs` | `limits:v1:outstanding_jobs:` (counter version 3), `limits:v2:job_claims:` (claims and history markers) |

Each converter is a pure function. It reads `[]storage.TransferRecord` with
logical keys and returns the complete output for its prefixes, sorted by key.
A refusal wraps `ErrUpgradeRefused` and names the key or the claim.

## Test data

`internal/jobs/testdata/upgrade-v121.jsonl` holds 4 records, and
`internal/limits/jobslots/testdata/upgrade-v121.jsonl` holds the counter
record. Each record is a byte-exact copy of the `value` field in the SU1
Valkey export `kv.jsonl` (fixture digest
`sha256:8bd060e2130fbaf782394734dd033c5a5123d904d090f2ae932ee21fc514a1fb`).
All 4 source records have `pttl_ms` -1 (no expiry).

| Key (logical) | Content |
|---|---|
| `batches:v1:account:YWNjdC1hbHBoYQ:id:YmF0Y2gtNTRi…` | completed batch, 2 lines |
| `jobs:v1:account:YWNjdC1hbHBoYQ:id:am9iLTE5ODRh…` | completed video, asset 24 bytes |
| `jobs:v1:account:YWNjdC1hbHBoYQ:id:am9iLWNmNTVi…` | running video, provider job `vid_su1_1` |
| `limits:v1:outstanding_jobs:acct-alpha` | `1` |

The records hold no secret, no admin key, no credential record, and no
request ID. `key_id` is a key identifier, not a key, and it is not in the
manifest `test_secrets`.

## Schema history

`git log` shows one commit that changes the job and batch schemas between
v1.2.1 and `dd4b383f`: `a1a08df8` (#387). It moves jobs from 1 to 6 and
batches from 1 to 5. No interim version shipped. Each change is an
addition. No field is renamed, removed, or retyped.

New job fields and their values:

| Field | Accounted job | Unaccounted (running) job |
|---|---|---|
| `slot_id` | empty | `slot-<hex>`, derived from the operation, account, kind, and job ID |
| `notification_attempted_at` | `accounted_at` | zero |
| `valuation`, `catalog_generation`, `reservation_id` | zero | zero |
| asset digest | empty | empty |
| native, correction, and administrator fields | zero | zero |

The provider job ID moves unchanged into the unexported `providerJobID`
field.

New batch fields: `results_released` true, `run_finished` true, and all
other new fields zero (`claimed_lines` 0, no slot claim, no authorization,
no stored-bytes bound). Only terminal batches convert.

## Rules and their reasons

1. **Accounted jobs hold no claim.** v1.2.1 settlement (`accounting.go`)
   stamps `AccountedAt`, records usage, notifies, and then releases the slot
   in the same call. So the slot is free and the notification is sent.
2. **Unfinished jobs keep their slot.** v1.2.1 `Submit` reserves the slot
   before the provider call and keeps it until settlement. Each such job gets
   a deterministic claim ID and an `UpgradeSlot`. The same operation gives
   the same ID, and another operation gives another ID.
3. **Unfinished jobs need a provider reference.** v1.2.1 adopts the provider
   job ID before it creates the record, so each v1.2.1 job has one. A record
   without one is refused, because the current gateway cannot poll it.
4. **Unfinished batches are refused.** v1.2.1 cannot resume a batch after a
   restart, and the current runner needs a caller authorization that v1.2.1
   did not record. The refusal tells the operator to call
   `POST /v1/batches/{id}/cancel` on v1.2.1 before the upgrade.
5. **The counter total comes from the claims.** The v1.2.1 value is decoded,
   checked, and dropped. The current owner requires total = held claims
   (`VerifyRecoveryTotal`). The v1.2.1 value cannot set the total:
   - It can be above the work: a batch run that a restart ended never ran
     its release defer.
   - It can be below the work, or negative: v1.2.1 `reserveBatchSlot` does
     nothing when the bound is 0 or less, but `run` always calls
     `releaseBatchSlot` in its defer (`v1.2.1:internal/jobs/batch_service.go`
     lines 176, 226, 456–470).
   An account with a counter and no claims gets total 0 and its history
   marker. The decoder accepts each canonical decimal `int64`, including a
   negative value. All three v1.2.1 backends write this form (Valkey
   `INCRBY`, and Badger and memory through `SerializeInt64`, which is
   `fmt.Sprintf("%d")`).
6. **Typed seam.** `jobs.UpgradeJobs` returns `[]jobs.UpgradeSlot`.
   `jobslots.UpgradeOutstandingJobs` takes `[]jobslots.UpgradeClaim`, which
   jobslots declares. Neither package imports the other. The tests map one
   to the other, as SU5 will.

## Fail-before evidence

```console
$ mv internal/jobs/upgrade.go internal/limits/jobslots/upgrade.go /tmp/...   # moved aside
$ GOTOOLCHAIN=go1.27.4 GOWORK=off go test ./internal/jobs ./internal/limits/jobslots -run Upgrade -count=1 -timeout 300s
internal/jobs/upgrade_test.go:97:35: undefined: jobs.UpgradeJobs
internal/jobs/upgrade_test.go:101:28: undefined: jobslots.UpgradeOutstandingJobs
FAIL	github.com/agentstation/starport/internal/jobs [build failed]
FAIL	github.com/agentstation/starport/internal/limits/jobslots [build failed]
exit=1
```

The files were then put back. Two tests prove that the current readers
refuse the unconverted records:

- `TestUpgradeSourceIsRefusedByCurrentReaders`: the job `Get` returns
  `ErrCorruptRecord` ("unsupported schema 1"), the batch `Get` returns
  `ErrCorruptBatchRecord`, and the slot total returns `ErrHistoryUnknown`.
- `TestUpgradeSourceCounterIsRefusedByCurrentStore`: `Total` and `Reserve`
  return `ErrHistoryUnknown` on all three backends.

## Acceptance

| Criterion | Result | Evidence |
|---|---|---|
| Strict decoders pass with 0 refusals | met | `TestUpgradeJobsConvertsV121Fixture` and `TestUpgradeOutstandingJobsConvertsV121Fixture`: the converters return no error, and the current repositories decode each output field. |
| `slots.Verify` passes with 0 refusals | met | `VerifyRecoveryRecord` accepts each output record, `VerifyRecoveryTotal` accepts each account, and `VerifyRecoveryAttachment` accepts the claim with its job (`TestUpgradedRecordsPassRecoveryReferenceChecks`, `TestUpgradedClaimNeedsItsWork`). |
| Job and batch reference checks pass with 0 refusals | met, through the replica of the index joins (see below) | `TestUpgradedRecordsPassRecoveryReferenceChecks`: at 2026-12-03T12:00:00Z and 2027-01-15T12:00:00Z the report is jobs 2, batches 1, claims 1, held 1, attachments 1, refusals 0. The fixture batch files are counted as missing (2); that count is not a refusal. `TestUpgradedBatchFindsItsFiles` proves the file-present branch: the current file writers (`Service.Upload`, `Service.PrepareOutput`) create the input and output files, a copy of the fixture batch names their IDs, and `VerifyRecoveryBatch` returns 0 missing files. With the input ID set to the output file, it refuses with `ErrCorruptBatchRecord`. |
| A terminal job that v1.2.1 did not account | met | `TestUpgradedUnaccountedTerminalJobSettlesItsSlot`: the completed fixture job with a zero `accounted_at` gets a claim; the report is claims 2, held 2, attachments 2, refusals 0. `Refresh` settles it without a provider poll, accounts and notifies once, and releases the claim (total 1). |
| In-progress job keeps its provider reference and a current gateway polls it | met | `TestUpgradedRunningJobKeepsItsProviderReference`: `Reconcile` polls `Handle{deepinfra, alibaba/wan2.2-t2v-a14b, vid_su1_1}`. After a terminal report the slot is released (total 0), the job is accounted once, and the notifier is called once. |
| Counter differs from the work: rule stated and both cases tested | met | Rule 5. `TestUpgradeSlotTotalsFollowTheWorkThatHoldsSlots` (jobslots): counter equal (2), above (5), below (1), zero, and negative (-1) all give the same output and total 2; `TestUpgradeCounterWithoutWorkBecomesAnEmptyHistory`: counter 3 with no work gives total 0. |

The slot and reference criteria run through `checkUpgradeReferences` in the
jobs test, not through the recovery entry point. It replicates the order and
the joins of `backupJobSlotIndex` (`internal/recovery/jobslot_index.go`) with
the exported owner functions. The full `recovery.InspectBundleReferences`
needs SQL, blobs, and internal test helpers, so SU5 runs it on the full
image.

## Commands

| Command | Result |
|---|---|
| `TEST_VALKEY_URL=redis://127.0.0.1:56413 GOTOOLCHAIN=go1.27.4 GOWORK=off go test ./internal/jobs ./internal/limits/jobslots -run Upgrade -count=1 -v -timeout 300s` | pass: 16 top-level tests, 84 PASS lines (11 of them on valkey), 0 skips, 0 failures |
| `go vet ./internal/jobs ./internal/limits/jobslots` | pass |
| `gofmt -l internal/jobs internal/limits/jobslots` | pass (no output) |
| `make lint` (golangci-lint v2.14.0) | pass: 0 issues. The first run exited 2 with "parallel golangci-lint is running", because another lane held the lock. The final run passed. |
| `bash scripts/verify-package-layout.sh` | pass |
| `bash scripts/verify-dependency-direction.sh` | pass: 6 passed, 0 failed |
| `bash scripts/verify-doc-links.sh` | pass |

The module does not declare goago, so no goago check ran.

## Findings that change the plan

1. An unfinished v1.2.1 batch refuses the upgrade. The runbook must tell the
   operator to cancel each running batch on v1.2.1 first.
2. The output prefix `limits:v2:job_claims:` is not in the census prefix
   list. SU5 and SU7 must include it in the converted image and the
   namespace.
3. Converted jobs have no valuation, catalog generation, or reservation. A
   job that settles after the upgrade records usage with
   `CostUnavailableReason` (`no_usage` or `no_pricing`), and no budget
   settlement applies.
4. The asset digest is empty, so asset verification checks only the size.
5. The schema history is one squashed commit (`a1a08df8`). No interim
   versions need a path.
6. Batch file records belong to the files lane (SU4d). This lane cannot make
   file records with fixed IDs (`files.File.blobKey` is unexported), so the
   check counts 2 missing batch files. A joint check must include the files
   converter output.
7. The fixture running job is about 8.5 h old at the upgrade time, past the
   1 h automatic poll lifetime. As on v1.2.1, it needs explicit
   reconciliation after the upgrade.
8. SU5 owns the mapping from `jobs.UpgradeSlot` to `jobslots.UpgradeClaim`.
   SU5 must also give `jobs.UpgradeJobs` one stable operation ID for the
   whole upgrade run. The operation ID sets each claim ID, so it changes the
   job bytes and the claim keys. A resume with another ID gives other bytes.
9. The v1.2.1 counter can be negative (rule 5). This is a v1.2.1 defect, and
   the converter drops the value.
10. A terminal v1.2.1 job without `accounted_at` (a settlement that stopped
    before accounting) keeps its slot as a claim. The current gateway
    settles it on the next `Refresh` and then releases the claim.
