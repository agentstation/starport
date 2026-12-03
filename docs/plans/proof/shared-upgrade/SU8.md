# SU8 proof: upgrade approval with the first catalog grant

Branch `codex/su8-approval`, from origin/main `dd4b383f`. Owner answer Q1:
grant.

## Change

- `internal/recovery/upgrade_approval.go`
  - `UpgradeApproval{PathID, ConvertedDigest, ProofDigest}` and
    `UpgradeApproval.Evidence()`. The evidence is
    `upgrade:<path>:<converted digest>:<proof digest>`.
  - The path ID rule is the same as `validName` in the SU2 runner
    (`internal/upgrade/path.go` on `codex/su2-runner`): 1–64 bytes, no colon,
    no space, no control character. The package does not import
    `internal/upgrade`.
  - The digest rule is lowercase hexadecimal SHA-256 (64 characters), the
    same as `historyDigest` and the bundle `Digest`. A `sha256:` prefix
    refuses.
  - `Witness.ApproveUpgrade(ctx, backend, expected, identity, approval,
    operation)`. It refuses with `ErrConflict` before any write when
    `expected` is not epoch 1 or is open. It validates the evidence. It calls
    `prepareAuthority` for the KV authority record. Then one SQL `UPDATE`
    opens the row and sets `bootstrap_allowed = 1`, with a full
    compare-and-set `WHERE` (deployment, epoch 1, gate 0, expected backend
    and evidence). It requires one affected row.
- The method does not call `Approve`, because `replaceWith` sets
  `bootstrap_allowed = 0`. Two SQL updates would leave an open record with
  no grant after a process exit, and the retry would return early.

## Test image

`newUpgradeApprovalImage` (`upgrade_approval_test.go:35`) builds the image
with the current writers, as census H6 did:

- an isolated PostgreSQL schema at the current migrations (`Migrate`);
- Valkey database 0, deployment ID `upgrade-approval-<random>`, so all keys
  are in the `{starport:v1:<base64 ID>:}kv:` namespace;
- one account record from `account.Repository.Create(acct-ns)`, which also
  writes its budget holder record;
- the closed epoch-1 record from `Witness.Initialize`.

The image holds no `recovery:authority:v1` record and no catalog
generation. The test asserts this. Cleanup deletes every key in the
namespace. The tests do not use Valkey database 14.

## Fail-before

A temporary probe (not committed) ran the existing `ApproveAuthority` on the
same image with the same upgrade evidence, then required `CheckBootstrap` to
succeed:

```text
$ go test ./internal/recovery -run ApproveUpgradeFailBeforeProbe -count=1 -v -timeout 300s
=== RUN   TestApproveUpgradeFailBeforeProbe
    Error: Received unexpected error:
           catalog bootstrap permission is consumed; recovery is required
    Messages: SU8 acceptance: an upgraded deployment must permit its first catalog publication
--- FAIL: TestApproveUpgradeFailBeforeProbe (0.24s)
FAIL
exit=1   ($pipestatus[1])
```

`TestApproveUpgradeContrastApproveAuthority` keeps this fact as a permanent
test: `ApproveAuthority` on the image gives `ErrBootstrapConsumed`.

## Acceptance

| Criterion | Status | Evidence |
|---|---|---|
| A record at epoch 2 or later refuses. | Met | `TestApproveUpgradeRefusesLaterEpoch`: epoch 2 from `Approve` then `Close`. `ErrConflict`. The stale epoch-1 record also refuses. SQL row and KV key set are unchanged. |
| An open record refuses. | Met | `TestApproveUpgradeRefusesOpenRecord`: open epoch 1 from `Approve`. `ErrConflict` for the open record and for the stale closed record. Nothing written. |
| After success, `Witness.Current` is open. | Met | `TestApproveUpgradeOpensClosedEpochOneWithCatalogGrant`: `Current` equals the open record with the backend identity and the exact evidence. The KV record decodes to version 1, the record, and the operation ID. |
| `CheckBootstrap` permits one publication. | Met | Same test: `CheckBootstrap` succeeds, `ConsumeBootstrap` succeeds, then `ErrBootstrapConsumed` and `ErrConflict`. An exact retry after success returns the same record and grants no second publication. |
| `OpenAuthority` succeeds. | Met | Same test, and after the interrupted retry. |
| A process exit after the KV write and before the SQL update leaves the record closed. | Met | `TestApproveUpgradeInterruptedAfterAuthorityWrite`: the store seam commits the real KV write, then returns an error. The KV record exists, `Current` equals the closed record, and `OpenAuthority` returns `ErrClosed`. The exit is simulated in-process at the store seam, not with a child process. |
| An exact retry finishes with the same record. | Met | Same test: the retry succeeds, reuses the same KV bytes, opens the record, and `CheckBootstrap` and `OpenAuthority` succeed. |
| A retry with a different digest refuses. | Met | Same test, and the success test: a different converted digest, a different proof digest, or a different operation ID gives `ErrConflict`. The KV bytes and SQL row are unchanged. |
| Invalid approval writes nothing. | Met | `TestApproveUpgradeRefusesInvalidApproval`: bad path IDs, missing, uppercase, prefixed, or short digests, an empty operation ID, and a nil backend all refuse. Nothing written. |

Two mutations confirm the tests. Without the epoch-1 guard,
`TestApproveUpgradeRefusesLaterEpoch` fails (the KV write happens before the
SQL refusal). With `bootstrap_allowed = 0`, the success test and the
interrupted test fail.

## Commands

Services: compose project `su-su8-approval`, the CI images, PostgreSQL
`127.0.0.1:55416`, Valkey `127.0.0.1:56416`.
`GOTOOLCHAIN=go1.27.4 GOWORK=off`,
`TEST_POSTGRES_URL=postgres://postgres@127.0.0.1:55416/starport_test?sslmode=disable`,
`TEST_VALKEY_URL=redis://127.0.0.1:56416`.

| Command | Result |
|---|---|
| `go test ./internal/recovery -run ApproveUpgrade -count=1 -v -timeout 300s` | Pass. 6 tests ran, 0 skipped. |
| `go test ./internal/recovery -count=1 -v -timeout 900s` | See the final report. |
| `go vet ./internal/recovery` | Pass. |
| `make lint` | Pass. 0 issues. |
| `bash scripts/verify-package-layout.sh` | Pass. |
| `bash scripts/verify-dependency-direction.sh` | Pass. 6 passed, 0 failed. |
| `bash scripts/verify-doc-links.sh` | Pass. |

## Findings for the plan

1. SU5 calls `ApproveUpgrade` with `UpgradeApproval{PathID, ConvertedDigest,
   ProofDigest}`. The digests must be lowercase hexadecimal SHA-256 without a
   prefix, because the evidence separates its fields with colons.
2. The operation ID that SU5 passes is bound into the KV authority record.
   A resume must pass the same operation ID, or the approve step refuses.
3. Q1 answer "grant" makes SU8 necessary. SU4e cannot close SU8 as
   no-action, because v1.2.1 writes no fleet head.
