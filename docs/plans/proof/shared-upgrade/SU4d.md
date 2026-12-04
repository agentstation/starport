# SU4d proof: file record converter

Branch `codex/su4d-files`, from origin/main `dd4b383f`. Go `go1.27.4`,
`GOWORK=off`.

## Scope from the census

The census (`codex/su1-fixture`,
`docs/plans/proof/shared-upgrade/census.md`, "Prefix decisions") gives one
convert prefix to SU4d:

```text
| `files:v1:account:` | convert | SU4d | schema 1, current 5 | H1 `FAIL`; L2 |
| `credentials:v1:` | copy | — | decodes; 3 values decrypt | H1 `ok 2`; L6 `credential_values` 3 |
| `identity:v1:` | copy | — (SU4b adds histories) | decodes; capture counts 1 budget history as unknown | H1 `ok 4`; L6 gateway keys `unknown_budget_histories` 1 |
| `presets:v1:` | copy | — | decodes, both revisions | H1 `ok 1` (`Get("su1-preset")`) |
```

"Output for the lead": "**SU4d** (records): `files:v1:account:` only.
Credentials, identity records, and presets copy."

So this task adds `internal/files/upgrade.go` only. It adds no `upgrade.go`
in `internal/credentials`, `internal/identity`, or `internal/presets`.

## Fail-before

The census refusal for the prefix: round L2, `files:v1:account:`,
`files: file record is invalid` (`52c62c2e…`), and H1
`files:v1:account: FAIL unsupported schema 1`.

The same refusal on the committed testdata, before `upgrade.go` existed. A
temporary test (`TestUpgradeFailBeforeSourceRecordsPassStrictDecoder`, not
committed) decoded each fixture record with `RecoveryFile.UnmarshalJSON`:

```text
$ GOTOOLCHAIN=go1.27.4 GOWORK=off go test ./internal/files -run Upgrade -count=1 -timeout 120s -v
files:v1:account:YWNjdC1hbHBoYQ:id:ZmlsZS05NGE1ZTY1YmZlMGY0NjlmYmVkNWFhYmJmMDRkNTIzOA: files: file record is invalid: unsupported schema 1
files:v1:account:YWNjdC1hbHBoYQ:id:ZmlsZS05YmUwMTkxZjIxYzc0MGJjOWQzZTRkN2MxMWFmMjdmMg: files: file record is invalid: unsupported schema 1
files:v1:account:YWNjdC1hbHBoYQ:id:ZmlsZS1jYjE0YzM1ZDU2Mjk0NThiODk0NGMxZWU1Mjc5ZjgwMA: files: file record is invalid: unsupported schema 1
strict decoder refusals: 3
--- FAIL: TestUpgradeFailBeforeSourceRecordsPassStrictDecoder
exit=1
```

`TestUpgradeRecordsConvertTheFixture` keeps this check: each source record
must refuse the strict decoder before conversion.

## Converter

`files.UpgradeRecords([]storage.TransferRecord) ([]storage.TransferRecord,
[]files.UpgradeStoredFile, error)` in `internal/files/upgrade.go`.

- Input: `files:v1:account:` records with logical keys and v1.2.1 bytes.
  Output: the same keys with schema 5 values, sorted by key, with the
  captured `ExpiresAtMillis`. It drops no record.
- It is pure. It needs no conversion time and no operation ID, because no
  field depends on them, so it takes neither.
- It decodes the v1.2.1 record with `RejectUnknownMembers` and requires
  `schema_version` 1. It requires the key to equal `storageKey(account, id)`.
  It encodes with `encodeFile` (which runs `File.Validate`) and then decodes
  the result with the strict `RecoveryFile.UnmarshalJSON` (which also runs
  `blob.ValidateKey`). Any failure refuses the whole call with
  `ErrCorruptRecord` and the key. A duplicate key also refuses.
- Only `UpgradeRecords` decodes the v1.2.1 format (`upgradeSourceRecord`).
  The gateway runtime decoder is not changed.

### Schema history and the value of each new field

`git log -S"StorageSchemaVersion = " -- internal/files/repository.go` shows
one change after v1.2.1: `a1a08df8` (#387, squashed) moved the schema from 1
to 5 and added the five fields together. `git show v1.2.1:internal/files/repository.go`
gives the v1.2.1 record: `schema_version`, `id`, `account`, `filename`,
`purpose`, `bytes`, `state`, `created_at`, `expires_at`, `blob_key`. These
fields copy unchanged.

| Field | Value | Reason |
|---|---|---|
| `metered` | `true` | The current code writes `s.meter != nil` (`service.go` Upload, `output.go` PrepareOutput), and `internal/app/app.go:609-611` always wires `files.WithMeter`. v1.2.1 counts each record in `limits:v1:stored_bytes:` and releases the bytes only after the record delete (`v1.2.1:internal/files/service.go` `remove`), so each captured record in each state is still counted (census: 26 + 308 + 910 = 1244). |
| `output_identity` | empty | v1.2.1 has no output identity. The current code sets it only in `PrepareOutput` for a new batch output. With it empty, a v1.2.1 batch output lists and reads as a plain file, as in v1.2.1 (`service.go` List). `jobs.VerifyRecoveryBatch` checks only the purpose of a batch output file. A completed batch does not prepare its output again. |
| `output_digest` | empty | Documented zero value. `File.Validate` permits a digest only with an output identity. A digest would also need the bytes, which a pure converter does not read. |
| `output_bound` | 0 | Documented zero value. `File.Validate` permits it only with an output identity. |
| `output_published` | false | Documented zero value. `File.Validate` refuses it without an output identity. |

### The blob key stays the same

`internal/blob/snapshot.go:276` `legacyBlobAddress(name)` returns
`blobAddress(objectsDir, name)` for a flat v1.2.1 name: the logical key is
`name`, and only the layout changes. So the converted record keeps
`blob_key`. `TestUpgradeRecordsVerifyTheirBytes` and
`TestUpgradeRecordsServeThroughTheService` read the fixture objects through
the current `blob.Filesystem` under the same flat names.

### Output for SU4a

`UpgradeStoredFile{Account, ID, Bytes, State}`, one for each output record,
in key order. SU5 maps it to the SU4a input. SU4a must write one attached
claim for each entry: holder `Account`, claim ID `ID`, size `Bytes`, not
released. A `ready` file needs a measured claim of exactly `Bytes`
(`storedbytes.VerifyRecoveryAttachment`). `State` is there because that
check depends on it. `internal/files` does not import an SU4a type.

## Test data

`internal/files/testdata/upgrade/kv.jsonl`: the 3 `files:v1:account:` lines
from `/tmp/starport-defects/su/fixture-v121/kv.jsonl`, unchanged.
`internal/files/testdata/upgrade/objects/`: the 3 objects that they name
(26, 308, and 910 bytes), unchanged. They hold no secret, admin key,
credential, or host name. The video asset is not a file record and is not
copied.

## Acceptance criteria

| Criterion | Result | Evidence |
|---|---|---|
| The converted records pass the strict decoder with 0 refusals | met | `TestUpgradeRecordsConvertTheFixture`: `RecoveryFile.UnmarshalJSON` on each of the 3 converted records, `refusals` = 0 |
| The retention of each file is kept | met | `TestUpgradeRecordsConvertTheFixture` compares `expires_at` and `created_at`; `TestUpgradeRecordsVerifyTheirBytes` at `2026-12-03T12:00:00Z` (not expired, bytes required) and `2027-01-15T12:00:00Z` (expired); `TestUpgradeRecordsServeThroughTheService` lists 3 files at the conversion time and 0 in the later window, and the sweep counts `Expired` 3 |
| The purpose of each file is kept | met | `TestUpgradeRecordsConvertTheFixture`: `user_data` 26, `batch` 308, `batch_output` 910; the service lists each with the source purpose |
| Return the list that SU4a needs | met | `UpgradeStoredFile` list; sum 1244 equals the census `stored_bytes`; `TestUpgradeRecordsServeThroughTheService` writes claims with the current meter from the list, and `storedbytes.VerifyRecoveryAttachment` accepts each converted record, the total is 1244, and the sweep releases it to 0 |
| Confirm the object key stays the same | met | `legacyBlobAddress` above; bytes read back through `Service.Open` equal the fixture objects |
| Pure and deterministic | met | `TestUpgradeRecordsAreDeterministic`: equal output for the input and its reverse; empty input gives empty output |
| Refusal names the key | met | `TestUpgradeRecordsRefuseAnUnreadableRecord`: 14 cases (other prefix, not JSON, unknown field, current schema, future schema, key mismatch, bad purpose, bad state, bad blob key, no blob key, negative size, no created time, too large, duplicate key) each return `ErrCorruptRecord` with the key and no partial output |

What I built: the 3 fixture `files:v1:account:` records and their objects,
plus stored-byte claims that the current `storedbytes.StorageMeter` writes
(`InitializeEmpty`, `Reserve`, `Attachment`, `Resize`) in place of the SU4a
output. SU5 proves the full fixture.

## Services

The converter is pure, and the tests use `storage.NewMockStore` and
`blob.NewFilesystem`. This lane started no container. Port 56414 and the
compose project `su-su4d-files` were not used.

## Commands

| Command | Result |
|---|---|
| `go test ./internal/files -run Upgrade -count=1 -timeout 180s -v` | pass, 6 tests, 19 subtests |
| `go test ./internal/files -count=1 -timeout 300s` | pass, 53 top-level tests |
| `go vet ./internal/files` | pass |
| `make lint` | pass, 0 issues |
| `bash scripts/verify-package-layout.sh` | pass |
| `bash scripts/verify-dependency-direction.sh` | pass, 6 passed, 0 failed |
| `bash scripts/verify-doc-links.sh` | pass |
| `bash scripts/verify-files-api.sh` | pass, 22 passed, 0 failed |

## Findings for the plan

1. The plan task block names four packages. The census gives a converter
   only to `internal/files`. Credentials, identity, and presets copy.
2. The SU4a input needs the file state, not only the account and size:
   `VerifyRecoveryAttachment` requires a measured claim equal to the file
   size for a `ready` file, and an attached, unreleased claim for every
   metered file. `UpgradeStoredFile` carries `ID` and `State` for this.
3. Every v1.2.1 file record becomes metered. So SU4a must make one claim for
   each file record, and the sum of the claims must equal the captured
   `stored_bytes` integer. On the fixture both are 1244. If a source total
   differs from the sum of its file records, SU4a or SU5 must refuse or state
   the rule. This task does not decide it.
4. The converter takes no conversion time or operation ID. The SU5 call
   site does not pass them.
