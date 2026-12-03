# SU4b proof: budget history converters

Task SU4b of the shared-upgrade plan. Branch `codex/su4b-budgets` from
`origin/main` at `dd4b383f`. Go `go1.27.4`, `GOWORK=off`.

## Test environment

| Store | Address |
|---|---|
| PostgreSQL | `127.0.0.1:55412`, database `starport_test` (compose project `su-su4b-budgets`) |
| Valkey | `127.0.0.1:56412` (same compose project) |
| Badger | in-process, in a test temporary directory |
| SQLite | in-process, in a test temporary directory |

## What this lane builds

| Package | Function | Input prefixes | Output |
|---|---|---|---|
| `internal/account` | `UpgradeAccounts` | `account:v1:account:` | the same keys; each limit gets a history ID; typed holders |
| `internal/apikey` | `UpgradeKeys` | `identity:v1:` | the same keys; each key limit gets a history ID; typed holders |
| `internal/usage` | `UpgradeWindowUsages` | `usage:v1:agg:` | typed window counters (Q2); no records |
| `internal/limits/reservation` | `UpgradeBudgets` | typed holders and openings | `budget:v1:holder:`, `budget:v1:history:`, `budget:v1:meter:`, `budget:v1:team-origin:` |
| `internal/identity` | `UpgradeTeamBudgets` | SQL `teams`, `team_budget_origins` | one SQL transaction; typed team budgets |

`reservation.UpgradeHistoryID` gives each history ID. It is the hex SHA-256
digest of a domain string, the operation ID, the scope, the holder, the
dimension, and the interval. The proof on each history head and window is
`upgrade:<operation>`.

Each converter is pure, except `UpgradeTeamBudgets`, which takes the SQL
handle as an argument and does the one allowed SQL write. Equal arguments
give equal bytes. Each refusal names the key, or the team ID for SQL.

## Fail-before

The probe was a temporary test in `internal/limits/reservation`. It wrote the
v1.2.1 account and key records without conversion to Badger, captured them
through `storage.OpenRecordTransfer`, and ran the same recovery checks as the
acceptance test (`requireUpgradedHistories`). The probe file was then deleted.

```text
$ GOTOOLCHAIN=go1.27.4 GOWORK=off go test -timeout 5m -count=1 \
    -run TestUpgradeProbeRawRecords ./internal/limits/reservation
--- FAIL: TestUpgradeProbeRawRecords (0.16s)
    Error: Should be zero, but was 3
    Messages: unknown_account_budget_histories
FAIL
exit=1
```

The unit tests also prove the starting state: `TestUpgradeAccountsGivesKnownHistories`
requires 3 unknown account budget histories on the raw records, and
`TestUpgradeKeysGivesKnownHistories` requires the raw recovery report
`{UnknownBudgetHistories: 1, Keys: 3, HashIndexes: 3}`.

## Acceptance criteria

| Criterion | Result | Evidence |
|---|---|---|
| Converted records report `unknown_account_budget_histories: 0` | met | `TestUpgradeFixtureHoldersAdmitBelowLimit` (Badger and Valkey) and `TestUpgradeAccountsGivesKnownHistories`: `CheckBackupLimits` sums 0 over the 3 accounts |
| Key history check passes | met | `apikey.VerifyRecoverySnapshot` gives `{Keys: 3, HashIndexes: 3}` with `UnknownBudgetHistories: 0` (same tests, and `TestUpgradeKeysGivesKnownHistories`) |
| Team history check passes | met | `CheckBackupHistory` for the team month meter is true; `InitializeTeamHistory` with the real `identity` team repository returns nil (no fresh grant) |
| `acct-alpha` spend 5000000000/month, 36012000 used: below the limit succeeds, above gives `ErrExhausted` | met | `TestUpgradeFixtureHoldersAdmitBelowLimit/{badger,valkey}/account_spend`: bound 4963988001 gives `ErrExhausted`, bound 4963988000 succeeds, then bound 1 gives `ErrExhausted` |
| `alpha-key` 1000000000/day, 36009000 used | met | `.../key_spend`: same three steps with room 963991000 |
| Team Alpha 2000000000/month, 0 used | met | `.../team_spend`: same three steps with room 2000000000 |
| Two runs with the same operation give the same bytes | met | `TestUpgradeFixtureIsDeterministic` (full pipeline on two fresh SQL stores, including the `teams.record` bytes); `TestUpgradeBudgetsIsDeterministic`, `TestUpgradeAccountsIsDeterministic`, `TestUpgradeKeysIsDeterministic` (reversed input too) |
| Later window (`2027-01-15T12:00:00Z`) opens at 0 | met | `TestUpgradeFixtureLaterWindowOpensAtZero`: 5 windows, each starts at the 2027 window and has `SeedConsumed` 0 and `Consumed` 0; `TestUpgradeBudgetsLaterWindowOpensAtZero` |

The admission test also covers `acct-alpha` tokens (1000000/day, 90 used).
It reads each holder through its live repository (`account.Repository.GetByID`,
`apikey.Repository.GetByID`, `identity` `Teams.GetByID`) after the converted
records are in the store.

`TestUpgradeBudgetsMatchesEstablishWindow` proves the reservation output
against the live writers. The holder marker bytes equal `FreshHolderIdentity`.
The team-origin receipt bytes equal the receipt that the mutation encoder
writes. The history head and window bytes equal what `EstablishWindow` writes
on Badger and Valkey for the same meter, history, time, and opening.
`VerifyBackupRecord` and `CheckBackupHistory` accept each record.

### What this lane built

As common wave 2 permits, each criterion is proved on this lane's prefixes
only. The test inputs are the fixture records in `testdata` plus the SQL team
row. The test runs the five converters in order. It writes the converted
`account:v1:`, `identity:v1:`, and `budget:v1:` records to a fresh store with
`CompareAndSwapBatch`. It does not write the `usage:v1:` records, because
they copy unchanged and the budget path does not read them. SU5 proves the
full fixture.

The admission test runs on the store's real clock, not on the fixture time.
So it moves each counter of the fixture's current window to the window that
holds the store time before it makes the openings. The determinism and
later-window tests use the fixed times and no move. The admission test reads
the store time once and then reserves on the real clock. Every day, week, and month window starts at
00:00 UTC, so when 00:00 UTC is less than two minutes away the test waits
until it has passed before it reads the store time
(`waitPastNearUTCDayBoundary`).

## Upgrade after rollback

Rule: a second upgrade after a rollback runs with a new operation ID. The
rollback deletes the namespaced records, which include all `budget:v1:`
records and the converted account and key records. The upgrade reads the
v1.2.1 account and key records again. The SQL schema, the
`team_budget_origins` rows, and `teams.record` stay. So after the rollback,
a team record is in one of two states:

1. It still holds the history ID of the first operation.
2. v1.2.1 wrote it again (for example, an edit of the team) without the
   history ID. v1.2.1 decodes team records without strict member checks, so
   it accepts the `history_id` member in state 1 while it runs.

In both states:

- Account and key history IDs come from the new operation ID. They differ
  from the first run. No budget record of the first run remains, so no
  record refers to the old IDs.
- A team keeps the non-empty history ID in its `team_budget_origins` row.
  `UpgradeTeamBudgets` does not ask for a new ID when the row has one. In
  state 1 it changes no row. In state 2 it writes the retained ID into
  `teams.record` again. It returns the team budget in both states.
- `UpgradeBudgets` then writes the team history head and the team-origin
  receipt with the retained ID. The SQL row, the team record, and the budget
  head agree.

Test: `TestUpgradeAfterRollbackKeepsTeamOrigin`, with one subtest for each
state. It runs operation `su4b-first`, keeps the origin row, restores the
v1.2.1 `teams.record` bytes in state 2 only, and runs `su4b-second` on a
fresh store. Then it checks the IDs above, that `teams.record` equals the
first run's record, the SQL row (`history_id` equal to the first ID,
`initialize_allowed` 0), the recovery checks, and admission.

## Commands

| Command | Result |
|---|---|
| `TEST_POSTGRES_URL='postgres://postgres@127.0.0.1:55412/starport_test?sslmode=disable' TEST_VALKEY_URL=redis://127.0.0.1:56412 go test -timeout 10m -count=1 -v ./internal/limits/reservation ./internal/account ./internal/apikey ./internal/identity ./internal/usage -run Upgrade` | pass: 5 packages ok; 21 top-level tests, 95 with subtests; 0 fail; 0 skip. The `postgres` (2) and `valkey` (6) subtests ran. |
| `go vet ./internal/limits/reservation ./internal/account ./internal/apikey ./internal/identity ./internal/usage` | pass |
| `make lint` | pass, `0 issues.` |
| `bash scripts/verify-package-layout.sh` | pass |
| `bash scripts/verify-dependency-direction.sh` | pass, 6 passed, 0 failed |
| `bash scripts/verify-doc-links.sh` | pass |

All Go commands ran with `GOTOOLCHAIN=go1.27.4 GOWORK=off`.

## Testdata

The JSONL files come from the SU1 fixture capture
(`/tmp/starport-defects/su/fixture-v121/kv.jsonl`) through an untracked
script, `/tmp/su4b-scripts/extract.py`. Each row is
`{"key", "value", "expires_at_millis"}` with a logical key.

- `internal/account/testdata/upgrade-v121.jsonl`: the 3 `account:v1:account:`
  records.
- `internal/apikey/testdata/upgrade-v121.jsonl`: 7 `identity:v1:` records:
  3 keys, 3 hash indexes, and the collection. The script drops the admin
  key, its hash index, and the initial marker, and sets the collection count
  to 3.
- `internal/usage/testdata/upgrade-v121.jsonl`: the 54 `usage:v1:agg:`
  counters, 9 of them for the gateway scope. The expiry is the window end
  plus the 30-day v1.2.1 retention.
- `internal/identity/testdata/upgrade-v121-teams.jsonl`: the one SQL `teams`
  row.

This capture is not the one that the census describes. Its team ID is
`cbb37fe3-8d74-41e3-8846-d3b342c263b1`; the census names `44f33ef5-…`. The
limits and the usage amounts are the ones that the SU4b brief names.

No `manifest.json` `test_secrets` value, admin key, or credential record is
in the testdata. A grep for the master key, the admin key ID, and the two
object keys found nothing. A grep for the build host name found nothing. The
testdata holds no request ID: the only `request` text is the 18 `requests`
counter names in the usage keys.

## Findings that change the plan

1. The census decision "copy" for `account:v1:account:` and `identity:v1:`
   is wrong for records that hold a limit. v1.2.1 limits have no
   `history_id`, and the current recovery checks count each one as unknown
   (3 account budgets, 1 key budget). These records change. Only the history
   ID changes; the revision and all other bytes stay.
2. The SQL `teams.record` also changes: the team budget gets its history ID.
   The plan names only `team_budget_origins`.
3. The budget namespace needs two record kinds that the plan does not name:
   a holder marker (`budget:v1:holder:`) for each account and key, and a
   team-origin receipt (`budget:v1:team-origin:`) for each team budget.
   Without the receipt, `InitializeTeamHistory` cannot verify the team
   history.
4. `internal/identity` cannot import `internal/limits/reservation`, because
   the reservation tests import `identity` (import cycle). So
   `UpgradeTeamBudgets` takes the history ID source as a callback
   (`UpgradeHistoryIDs`). The composition calls it with
   `reservation.UpgradeHistoryID`.
5. The usage counters copy unchanged. Only the current window of each meter
   becomes an opening. Earlier windows, the `requests` counters, and the
   gateway scope are not budget inputs.
