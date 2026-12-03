# SU7b proof: the upgrade tool's Valkey connection

Task: SU7b (new; not in the plan yet). It closes the storage gap in
`docs/plans/proof/shared-upgrade/SU2.md`, "Findings for later tasks", on branch
`codex/su2-runner`.
Branch: `codex/su7b-connection` from `origin/main` at `dd4b383f`.

## Fail-before

The test file was written first. A stub `OpenUpgradeValkey` opened through
today's path: `OpenUnprefixedValkeySnapshotSource` plus a second `openValkey`
client for `CLIENT INFO` and `CLIENT LIST`, with the gateway options.

```text
TEST_VALKEY_URL=redis://127.0.0.1:56418 GOTOOLCHAIN=go1.27.4 GOWORK=off \
  go test ./internal/storage -run UpgradeValkey -count=1 -timeout 120s -v
exit=1
--- FAIL: TestUpgradeValkeyReadsTheKeyspaceOnOneNamedConnection
    CLIENT INFO keeps a verbatim prefix: "txt:id=6 ... name=starport ... db=11 ..."
--- FAIL: TestUpgradeValkeyNeverOpensASecondConnection
    CLIENT INFO keeps a verbatim prefix: "txt:id=9 ... name=starport ... db=11 ..."
--- PASS: TestUpgradeValkeyRefusesUnsafeSettingsAsTheGateway (10 subtests)
--- FAIL: TestUpgradeValkeyOptionsHoldOneNamedConnection
    expected: "starport-upgrade", actual: "starport"
```

The refusal test passes before and after. It proves that the new opener keeps
the gateway's refusals.

## Change

- `internal/storage/upgrade_connection.go` (new):
  - `upgradeValkeyClientName` (`starport-upgrade`), line 15. It is equal to
    `upgrade.ClientName` in `internal/upgrade`. `internal/storage` cannot import
    that package.
  - `OpenUpgradeValkey(ctx, ValkeyConfig) (*UpgradeValkey, error)`, line 30.
    It does the deployment-ID check of the unprefixed capture, then
    `upgradeValkeyOptions`, then `openValkeyClient`, then
    `unprefixedValkeySource`. It refuses a database with a `{starport:` key or
    an import barrier, as the unprefixed capture does.
  - `upgradeValkeyOptions`, line 53. It starts from the unchanged
    `valkeyConnectionOptions` (validation, TLS, CA, credentials, timeouts). It
    changes only these fields: `ClientName = "starport-upgrade"`,
    `PipelineMultiplex = -1`, `DisableAutoPipelining = false`,
    `BlockingPoolSize = 1`, `BlockingPoolMinSize = 0`, and
    `DialCtxFn = boundedValkeyDial(1)`. Every command of the tool (EVAL scan
    and read, PING, CLIENT INFO, CLIENT LIST) is a pipelined command on the one
    pipeline connection. A command that needs a pooled connection waits for the
    one dial slot and fails. It does not open a second client.
  - `(*UpgradeValkey).ClientView(ctx) (self, clients string, err error)`,
    line 69. It reads CLIENT INFO and CLIENT LIST on the tool's connection and
    removes the RESP3 verbatim prefix `txt:`. A server error reply is wrapped.
    A transport error becomes the gateway's category error, without endpoint
    text.
  - `(*UpgradeValkey).Enumerate`, line 94. The `UpgradeValkey` value is itself
    the `storage.RecordSource`. It delegates to the unprefixed snapshot source,
    which reads through the same `*ValkeyStore`.
  - `(*UpgradeValkey).Close`, line 99. It closes the store and so the
    connection.
- `internal/storage/valkey.go:35`: `openValkey` now calls the new
  `openValkeyClient(config, options, prefix) (*ValkeyStore, error)` at line 49. That
  function holds the former body (client, ping, pub/sub). `openValkey` keeps its
  signature and returns a nil interface on error.
- `internal/storage/transfer_unprefixed.go:15`:
  `OpenUnprefixedValkeySnapshotSource` now uses two small functions that the
  upgrade opener also uses: `checkUnprefixedSelection` (context and deployment
  ID before any dial) and `unprefixedValkeySource` (incarnation, import
  barrier, record transfer, `{starport:` refusal). Its behavior is unchanged.
  The scan and value code is not copied.

## For SU5

- The method set matches `upgrade.ValkeyConnection` exactly:
  `ClientView(context.Context) (self, clients string, err error)`.
- Use one value for both fence fields:
  `upgrade.Fence{Valkey: conn, Keyspace: conn}`. `*UpgradeValkey` has
  `Enumerate` directly; there is no `Keyspace()` method. It has no write
  method and does not satisfy `storage.KVStore` or `storage.RecordTransfer`.
- `OpenUpgradeValkey` requires a valid `DeploymentID` in the `ValkeyConfig`,
  as `OpenUnprefixedValkeySnapshotSource` does, although it reads no
  namespace.

## Acceptance

| Criterion | Status | Evidence |
|---|---|---|
| During a full keyspace read, CLIENT LIST shows exactly one connection named `starport-upgrade`, and its ID equals the ID in `self`. | met | `TestUpgradeValkeyReadsTheKeyspaceOnOneNamedConnection`: database 11 holds 302 unprefixed keys (more than one SCAN page of 256, one binary value, one value with a one-hour TTL). Before, inside `yield` at records 0, 150, and 301, and after the read, `checkUpgradeClientView` asserts: `self` and `clients` start with `id=` (no `txt:`), `self` has `name=starport-upgrade` and `db=11`, the tool's CLIENT LIST has exactly one `starport-upgrade` entry with the `self` ID, and a separate observer connection's CLIENT LIST has exactly that one ID. `TestUpgradeValkeyNeverOpensASecondConnection`: a BLPOP (pooled command) through the tool's client fails at the dial bound and is not served (not a nil reply). After it, the observer still sees exactly the one ID. |
| The record source returns the same records as `OpenUnprefixedValkeySnapshotSource`. | met | Same test: the sorted records of `conn.Enumerate`, with repeated identical records removed (SCAN can repeat a key), equal the 302 seeded records (value and expiry) and equal the sorted records of `OpenUnprefixedValkeySnapshotSource` on the same database. |
| Closing releases the connection. | met | Same test: after `conn.Close()`, the observer's CLIENT LIST has no `starport-upgrade` entry within 5 s (`require.Eventually`), and `ClientView` returns an error. |
| Unsafe settings refuse as the gateway connection refuses them. | met | `TestUpgradeValkeyRefusesUnsafeSettingsAsTheGateway`: 10 configurations, each with a valid deployment ID: insecure remote, `skip_verify`, fragment, negative database, CA file on plain text, cluster mode, database in URL and field, negative dial timeout, password conflict, one maximum connection. For each, `OpenValkey` refuses, and `OpenUpgradeValkey` returns nil and the exact `ValidateConnection` error, with no secret and no "connection failed" (no dial). An invalid deployment ID and a canceled context also refuse before a dial. `TestUpgradeValkeyOptionsHoldOneNamedConnection`: the upgrade options keep the gateway's address, database, timeouts, single-client, no-cache, and no-retry settings and change only the name and the connection bound. |

## Mutation checks

Each mutation was a temporary edit of `upgrade_connection.go`, reverted after
the run (`git diff` empty for that file).

| Mutation | Command | Result |
|---|---|---|
| Remove `options.DialCtxFn = boundedValkeyDial(1)` | `go test ./internal/storage -run TestUpgradeValkeyNeverOpensASecondConnection -count=1` | exit 1: "a second connection served a blocking command" |
| `PipelineMultiplex = 2` (four pipeline connections) | `go test ./internal/storage -run TestUpgradeValkeyReadsTheKeyspaceOnOneNamedConnection -count=1` | exit 1: the open fails with "context deadline exceeded", because the dial bound refuses the second pipeline connection |
| `PipelineMultiplex = 2` and no dial bound | same | exit 1: expected `["227"]`, actual `["227", "228"]`, "the tool's CLIENT LIST must hold exactly its own connection" |

## Real fence check (not committed)

The SU2 package `internal/upgrade` (`fence.go`, `journal.go`, `path.go`,
`upgrade.go` from `origin/codex/su2-runner`) was copied into this worktree as
untracked files with one scratch test. The test seeded 300 unprefixed keys on
database 11, closed the seeding client, and opened `OpenUpgradeValkey`:

- `var _ ValkeyConnection = (*storage.UpgradeValkey)(nil)` compiled.
- `checkValkeyClients(ctx, conn)` returned database 11 with no error.
- `DigestKeyspace(ctx, conn)` returned 300 records.
- After a second client connected to database 11, `checkValkeyClients`
  returned `ErrFenceOpen` ("1 other Valkey clients on database 11").

Command: `TEST_VALKEY_URL=redis://127.0.0.1:56418 go test ./internal/upgrade
-run ScratchSU7b -count=1 -v`: pass. The directory was then deleted, and
`git status` showed no `internal/upgrade` file.

## Commands

Services: one Valkey from the CI image
(`ghcr.io/agentstation/fixtures/valkey@sha256:9acdf6f0…`), compose project
`su-su7b-connection`, host port 56418. The new tests use database 11. The
full storage run also uses database 0 and database 13
(`TEST_UNPREFIXED_VALKEY_URL`). The app tests use databases 13 and 14. All
with `GOTOOLCHAIN=go1.27.4 GOWORK=off`. The containers and volumes were
removed at the end.

| Command | Result |
|---|---|
| `TEST_VALKEY_URL=redis://127.0.0.1:56418 go test ./internal/storage -run UpgradeValkey -count=1 -timeout 120s -v` | pass; 4 tests, 10 subtests |
| `TEST_VALKEY_URL=redis://127.0.0.1:56418 TEST_UNPREFIXED_VALKEY_URL=redis://127.0.0.1:56418/13 go test -race ./internal/storage -count=1 -timeout 600s -json` | pass; 570 pass, 2 skip (`TestRecordTransferRejectsReplacementBackend`, `TestValkeyIncarnationRejectsReplacementBackend`: `TEST_VALKEY_REPLACEMENT_URL` is not set) |
| `TEST_VALKEY_URL=… TEST_UNPREFIXED_VALKEY_URL=…/13 go test ./internal/app -run Unprefixed -count=1 -timeout 600s -v` | pass; 2 pass, 1 skip (`TestUnprefixedMigrationPreservesRecordsAcrossProcessExit` needs PostgreSQL and object storage) |
| `TEST_VALKEY_URL=… TEST_UNPREFIXED_VALKEY_URL=…/13 go test -race ./internal/storage -run 'UpgradeValkey\|Unprefixed' -count=3 -timeout 300s` | pass |
| `go vet ./internal/storage` | pass |
| `gofmt -l internal/storage` | pass (no output) |
| `make lint` | pass (0 issues) |
| `bash scripts/verify-package-layout.sh` | pass |
| `bash scripts/verify-dependency-direction.sh` | pass (6 passed, 0 failed) |
| `bash scripts/verify-doc-links.sh` | pass |

## Findings that change the plan

- **The `proof` step cannot use this record source.** The plan's `proof`
  step requires "that the unprefixed keyspace digest equals the digest from
  step 1". It runs after `install-kv`, when the same database holds the
  namespaced keys. `UpgradeValkey.Enumerate` refuses any `{starport:` key, as
  `OpenUnprefixedValkeySnapshotSource` does (this brief requires the same
  records). Thus a `proof` digest through this source refuses. A resumed
  fence after `install-kv` refuses for the same reason. SU5 needs a decision:
  (a) a second enumeration that skips `{starport:` keys and the import
  barrier key, or (b) a `proof` digest that the plan defines differently.
  I did not build either, because the brief does not settle the choice.
- The plan has no SU7b task block. The lead adds it, with this file as proof.
- CI already runs the new tests. The "Verify durable work and complete backup
  storage" step runs all of `./internal/storage` under `-race` with
  `TEST_VALKEY_URL` set. The tests require database 11 to be empty and flush
  it after. No other test selects database 11. The `-p 1` in that step keeps
  other packages off the server at the same time.
- The CI Valkey health check (`valkey-cli ping`) is a short client on
  database 0. It does not affect these tests, because they count clients by
  name, not by database.
- `OpenUpgradeValkey` holds no PostgreSQL session. The fence's `SQLSession`
  stays with SU5 and the SQL owner.
