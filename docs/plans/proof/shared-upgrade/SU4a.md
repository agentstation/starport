# SU4a proof: stored-byte converter

Task: SU4a in the shared-upgrade plan (wave 2). Branch
`codex/su4a-storedbytes`, from origin/main `dd4b383f`.

## What changed

- `internal/limits/storedbytes/upgrade.go`: `UpgradeStoredBytes`,
  `UpgradeFile`, and `ErrUpgradeRecordInvalid`.
- `internal/limits/storedbytes/upgrade_test.go`: 7 tests.
- `internal/limits/storedbytes/testdata/v121-stored-bytes.jsonl`: the one
  `limits:v1:stored_bytes:` line from the SU1 fixture `kv.jsonl`, unchanged.
- `internal/limits/storedbytes/testdata/v121-files.json`: the account, ID,
  and size of the three fixture file records. The file records themselves
  are not copied, because SU4d owns that format. `Measured` is true because
  each file is `ready`. `Bound` is the `acct-alpha` stored-byte limit
  (10485760) from the census.

## Contract

```go
func UpgradeStoredBytes(source []storage.TransferRecord, files []UpgradeFile, at time.Time) ([]storage.TransferRecord, error)

type UpgradeFile struct {
	AccountID string
	FileID    string
	Size      int64
	Measured  bool  // true for a ready or deleting file, false for pending
	Bound     int64 // the bound that a later Resize of a pending claim applies
}
```

- Input prefix: `limits:v1:stored_bytes:` (logical keys).
- Output prefix: `limits:v2:stored_bytes:`, sorted by key, no expiry. One
  total for each account with a file or a v1 counter. One attached,
  unreleased claim for each file, with `Initial` = `Bytes` = `Size` and
  `CreatedAt` = `at` (UTC).
- Drops: every v1 counter record.
- Pure: no store, clock, or random source. Equal arguments give equal bytes.
  Input order and the time zone of `at` do not change the output.
- Refusals wrap `ErrUpgradeRecordInvalid` and name the key, or the file ID
  and account.

`Measured` and `Bound` are inputs because a current writer can call `Resize`
on an existing claim after the upgrade: `CommitOutput` and `RecoverOutput` in
`internal/files/output.go` do so for a batch output file. `Resize` on an
unmeasured claim applies `claim.Bound`. On a measured claim it accepts only the
same size.

## Rule: the file sum wins over the v1 counter

The total is the sum of the file sizes. The v1 counter is dropped, also when
it differs.

Evidence from the code:

- `VerifyRecoveryTotal` requires the total to equal the sum of the held
  claims. `VerifyRecoveryAttachment` requires each ready file to have a
  measured claim with the file size. So a total that is not the file sum
  fails backup verification.
- The v1.2.1 meter (`git show v1.2.1:internal/files/service.go`) ignores a
  failed `Release`, which leaves the counter too high. It does not count a
  zero-byte file. So the counter is not an exact record of the files.
- The v1.2.1 Valkey `Decrement` is `DECRBY` with no floor
  (`git show v1.2.1:internal/storage/valkey.go`), so a v1.2.1 counter can be
  negative. The converter accepts any decimal int64 and drops it.
- An account with a counter and no files gets a zero total.

The converter refuses a counter that is not a decimal int64 and a counter
with an expiry. v1.2.1 writes the counter only with `INCRBY` and `DECRBY`
(`git show v1.2.1:internal/limits/level_meter.go`), which store a decimal
int64 and set no TTL. So such a record is not a v1.2.1 counter.

Tests: `TestUpgradeStoredBytesUsesFileSumOverCounter` (counter 5000 above
the sum, 10 below it, 0, -26, a counter with no files, files with no counter
plus a zero-byte file, a deleting file).

## Fail-before

Census L5 recorded `backup create --unprefixed-valkey` on the fixture
refusing with `stored byte history requires recovery` (`07be9892…`).
`sha256("limits:v1:stored_bytes:acct-alpha")` is
`07be9892c4156e115dfddce91549a8166b875a57672ad998a3ca1fa107c5ea7c`, so L5 is
this record.

I repeated it against the real `newBackupStoredByteIndex` with a scratch test
in `internal/recovery` (not committed; `internal/recovery` is not an SU4a
path). It opens the index as `openBackupAccountingIndex` does and calls
`Add` on the raw fixture record:

```sh
GOTOOLCHAIN=go1.27.4 GOWORK=off go test -timeout 300s -count=1 ./internal/recovery -run TestSU4aScratchRawV1RecordFailsRealIndex
# Error: Received unexpected error: stored byte history requires recovery
# exit 1
GOTOOLCHAIN=go1.27.4 GOWORK=off go test -timeout 300s -count=1 -v ./internal/recovery -run TestSU4aScratchConvertedPassesRealIndex
# zz_su4a_scratch_test.go:58: real index verified 3 claims
# exit 0
```

To run it again, save this as `internal/recovery/zz_su4a_scratch_test.go`
and delete it after the run:

```go
package recovery

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/agentstation/starport/internal/limits/storedbytes"
	"github.com/agentstation/starport/internal/storage"
	"github.com/stretchr/testify/require"
)

func su4aIndex(t *testing.T) *backupStoredByteIndex {
	path := filepath.Join(t.TempDir(), "accounting.db")
	require.NoError(t, os.WriteFile(path, nil, 0o600))
	db, err := openKVSnapshot(path, false)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	tx, err := db.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })
	index, err := newBackupStoredByteIndex(t.Context(), tx)
	require.NoError(t, err)
	return index
}

func su4aFiles(t *testing.T) []storedbytes.UpgradeFile {
	data, err := os.ReadFile("../limits/storedbytes/testdata/v121-files.json")
	require.NoError(t, err)
	var files []storedbytes.UpgradeFile
	require.NoError(t, json.Unmarshal(data, &files))
	return files
}

var su4aSource = []storage.TransferRecord{{Key: "limits:v1:stored_bytes:acct-alpha", Value: []byte("1244")}}

func TestSU4aScratchRawV1RecordFailsRealIndex(t *testing.T) {
	index := su4aIndex(t)
	require.NoError(t, index.Add(t.Context(), su4aSource[0]))
}

func TestSU4aScratchConvertedPassesRealIndex(t *testing.T) {
	files := su4aFiles(t)
	converted, err := storedbytes.UpgradeStoredBytes(su4aSource, files, time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC))
	require.NoError(t, err)
	index := su4aIndex(t)
	for _, record := range converted {
		require.NoError(t, index.Add(t.Context(), record))
	}
	for _, file := range files {
		require.NoError(t, index.Attach(t.Context(), storedbytes.RecoveryAttachment{Holder: file.AccountID, FileID: file.FileID, Metered: true, Ready: true, Bytes: file.Size}))
	}
	count, err := index.Verify(t.Context())
	require.NoError(t, err)
	require.Equal(t, int64(3), count)
	t.Logf("real index verified %d claims", count)
}
```

The capture switch in `internal/recovery/references.go:109` refuses the
`limits:v1:stored_bytes:` prefix with `ErrStorageHistoryUnknown` before the
index runs. The committed test asserts the same refusal through the mirror
and through `VerifyRecoveryRecord`.

## Acceptance

| Criterion | Status | Evidence |
|---|---|---|
| The output passes `newBackupStoredByteIndex` verification with the three fixture files | met | Scratch test `TestSU4aScratchConvertedPassesRealIndex`: `Add` of each converted record, `Attach` of the three ready, metered files, `Verify` returns 3 claims and no error (exit 0). Committed test `TestUpgradeStoredBytesFixturePassesBackupVerification` repeats it with the same owner functions that the index calls (`VerifyRecoveryRecord`, `VerifyRecoveryTotal`, `VerifyRecoveryAttachment`, both pairing directions), at 2026-12-03T12:00Z and 2027-01-15T12:00Z. |
| Each account total equals the sum of its file sizes | met | Same test: `acct-alpha` total 1244 = 26 + 308 + 910. |
| The v1 records are dropped | met | Same test: every output key has the `limits:v2:stored_bytes:` prefix; 4 records (1 total, 3 claims). |
| A counter that differs from the file sum: rule decided, both cases tested | met | Rule above; `TestUpgradeStoredBytesUsesFileSumOverCounter`. |
| An unreadable record refuses and names the key | met | `TestUpgradeStoredBytesRefusesUnreadableInput` (18 cases). |
| Pure and deterministic | met | `TestUpgradeStoredBytesIsDeterministic`. |

The mirror has teeth: `TestUpgradeVerificationMirrorRejectsDamagedOutput`
rejects a missing claim, an extra file, a changed total, a changed file size,
and a missing total.

The output also matches and serves the live writer:

- `TestUpgradeStoredBytesMatchesLiveWriter`: the live `StorageMeter`
  (`InitializeEmpty`, `Reserve`, `Attachment`, `Resize`) writes the same keys
  and the same records for the three files, except `CreatedAt`.
- `TestUpgradeStoredBytesOutputServesLiveMeter`: with the output installed,
  `Total` reads 1244, `InitializeEmpty` keeps it, a measured claim refuses a
  new size, a `Reserve` past the bound refuses, `Release` is idempotent, and a
  pending claim applies its bound in `Resize`.

What I built: the `limits:v1:stored_bytes:acct-alpha` record and the three
file facts from the fixture, plus the records that the current
`StorageMeter` writes for the same files. SU5 proves the full image.

## Commands

All with `GOTOOLCHAIN=go1.27.4 GOWORK=off`. Valkey: my own container on
127.0.0.1:56411 (compose project `su-su4a-storedbytes`, the CI image
`ghcr.io/agentstation/fixtures/valkey@sha256:9acdf6f0…`).

| Command | Result |
|---|---|
| `TEST_VALKEY_URL=redis://127.0.0.1:56411 go test -timeout 300s -count=1 -v ./internal/limits/storedbytes -run Upgrade` | pass: 7 top-level tests, 41 PASS lines with subtests (memory, Badger, Valkey), 0 skip |
| `TEST_VALKEY_URL=redis://127.0.0.1:56411 go test -timeout 600s -count=1 -v ./internal/limits/storedbytes` | pass: 18 top-level tests, 0 fail, 0 skip |
| `go vet ./internal/limits/storedbytes` | pass |
| `make lint` | pass, 0 issues |
| `bash scripts/verify-package-layout.sh` | pass |
| `bash scripts/verify-dependency-direction.sh` | pass, 6 passed, 0 failed |
| `bash scripts/verify-doc-links.sh` | pass |
| `bash scripts/verify-files-api.sh` | pass, 22 passed, 0 failed |
| `bash scripts/verify-v1-architecture.sh` | pass, 11 passed, 0 failed |

## Findings for the plan

1. SU4d must install each converted file with `metered: true`, and SU5 must
   pass exactly that file set to `UpgradeStoredBytes`. An unmetered file with
   a claim, a metered file without a claim, or a claim without a file fails
   `VerifyRecoveryAttachment`.
2. SU5 maps each converted file to `UpgradeFile`: `Measured` is true for
   `ready` and `deleting` and false for `pending`. `Bound` is the account
   stored-byte limit (zero when there is none), which the account converter
   owns.
3. A `deleting` file gets an unreleased claim, so its bytes stay in the total
   until the current file cleanup retires the bytes and releases the claim.
   This matches the current writer, which releases only after `Retire`.
4. The plan task block names the argument `view`. Under the wave-2
   converter contract the signature takes the captured records, the typed
   file input, and the conversion time instead.
