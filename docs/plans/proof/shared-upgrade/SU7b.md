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
  - `OpenUpgradeValkey(ctx, ValkeyConfig) (*UpgradeValkey, error)`, line 31.
    It does the deployment-ID check of the unprefixed capture, computes the
    deployment's namespace (part 2), then `upgradeValkeyOptions`, then
    `openValkeyClient`, then `unprefixedValkeySource`. It refuses a database
    with an unprefixed import barrier at open, as the unprefixed capture does.
    A `{starport:` key refuses later, in `Enumerate`.
  - `upgradeValkeyOptions`, line 58. It starts from the unchanged
    `valkeyConnectionOptions` (validation, TLS, CA, credentials, timeouts). It
    changes only these fields: `ClientName = "starport-upgrade"`,
    `PipelineMultiplex = -1`, `DisableAutoPipelining = false`,
    `BlockingPoolSize = 1`, `BlockingPoolMinSize = 0`, and
    `DialCtxFn = boundedValkeyDial(1)`. Every command of the tool (EVAL scan
    and read, PING, CLIENT INFO, CLIENT LIST) is a pipelined command on the one
    pipeline connection. A command that needs a pooled connection waits for the
    one dial slot and fails. It does not open a second client.
  - `(*UpgradeValkey).ClientView(ctx) (self, clients string, err error)`,
    line 74. It reads CLIENT INFO and CLIENT LIST on the tool's connection and
    removes the RESP3 verbatim prefix `txt:`. A server error reply is wrapped.
    A transport error becomes the gateway's category error, without endpoint
    text.
  - `(*UpgradeValkey).Enumerate`, line 99. The `UpgradeValkey` value is itself
    the `storage.RecordSource`. It delegates to the unprefixed snapshot source,
    which reads through the same `*ValkeyStore`.
  - `(*UpgradeValkey).EnumerateBesideNamespace`, line 111 (part 2; see
    "Part 2" below).
  - `(*UpgradeValkey).Close`, line 127. It closes the store and so the
    connection.
- `internal/storage/valkey.go:45`: `openValkey` now calls the new
  `openValkeyClient(config, options, prefix) (*ValkeyStore, error)` at line 59. That
  function holds the former body (client, ping, pub/sub). `openValkey` keeps its
  signature and returns a nil interface on error.
- `internal/storage/transfer_unprefixed.go:15`:
  `OpenUnprefixedValkeySnapshotSource` now uses two small functions that the
  upgrade opener also uses: `checkUnprefixedSelection` (context and deployment
  ID before any dial) and `unprefixedValkeySource` (incarnation, import
  barrier, record transfer, `{starport:` refusal). Its behavior is unchanged.
  Since part 2, `unprefixedValkeySource` (line 41) returns
  `*unprefixedSnapshotSource`, and `OpenUnprefixedValkeySnapshotSource` checks
  its error before it returns, so it never returns a nil pointer in a non-nil
  interface.
  The scan and value code is not copied.

## For SU5

- The method set matches `upgrade.ValkeyConnection` exactly:
  `ClientView(context.Context) (self, clients string, err error)`.
- Use one value for both fence fields:
  `upgrade.Fence{Valkey: conn, Keyspace: conn}`. `*UpgradeValkey` has
  `Enumerate` directly; there is no `Keyspace()` method. It has no write
  method and does not satisfy `storage.KVStore` or `storage.RecordTransfer`.
- `OpenUpgradeValkey` requires a valid `DeploymentID` in the `ValkeyConfig`.
  `EnumerateBesideNamespace` skips that deployment's namespace.
- The `proof` step digests `EnumerateBesideNamespace`, not `Enumerate`.
  `DigestKeyspace` takes a `storage.RecordSource`, and a method with another
  name does not satisfy that interface. SU5 passes it through a small adapter in
  `internal/upgrade`, for example
  `type enumerateFunc func(context.Context, func(storage.TransferRecord) error) error`
  with an `Enumerate` method that calls the function, and
  `DigestKeyspace(ctx, enumerateFunc(conn.EnumerateBesideNamespace))`.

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

## Part 2: the source digest after the install

### Lead decision

Finding 1 of part 1, option (a). The `proof` step compares the digest of the
unprefixed (v1.2.1) keys with the digest from the `fence` step. After
`install-kv`, the same database also holds this deployment's namespaced keys.
A second enumeration on `*UpgradeValkey` skips them. `Enumerate` does not
change.

### Fail-before

The tests were written first, with a stub `EnumerateBesideNamespace` that
called `Enumerate`.

```text
TEST_VALKEY_URL=redis://127.0.0.1:56418 GOTOOLCHAIN=go1.27.4 GOWORK=off \
  go test ./internal/storage -run UpgradeValkey -count=1 -timeout 120s
exit=1
--- FAIL: TestUpgradeValkeyProofSkipsTheInstalledNamespace
    upgrade_connection_test.go:309: Received unexpected error
      (the "unprefixed capture requires a dedicated source database" refusal)
--- FAIL: TestUpgradeValkeyProofRefusesAnotherDeployment
    "unprefixed capture requires a dedicated source database without deployment
    namespaces" does not contain "\"{starport:v1:…:}kv:account:v1:other\""
--- FAIL: TestUpgradeValkeyProofSeesAChangedSourceKey
    Received unexpected error (the same refusal)
```

The four part-1 tests passed with the stub.

### Change

- `internal/storage/valkey.go:37`: new `valkeyNamespace(deploymentID)`. It
  holds the expression that `OpenValkey` had inline:
  `deployment.KeyPrefix`, the `durable KV deployment identity` error wrap, and
  `"{" + prefix + "}kv:"`. `OpenValkey` (line 27) now calls it. The key format
  and the error text do not change. This is the only edit to existing
  namespace code. It was necessary, because the brief forbids a second way to
  form the namespace and the old expression was inline. No barrier code
  changed.
- `internal/storage/upgrade_connection.go:111`:
  `(*UpgradeValkey).EnumerateBesideNamespace(ctx, yield) error`. Its doc
  comment says that the upgrade's `proof` step uses it. It calls the same
  record transfer as `Enumerate` (the inner source of the unprefixed snapshot
  source, on the same connection). Then for each record:
  - a key that starts with this deployment's `valkeyNamespace` is skipped. The
    namespace import barrier is `prefix + TransferBarrierKey`, the key that
    `valkeyTransfer.Claim` writes, so the same skip covers it. There is no
    separate barrier comparison;
  - any other key that starts with `{starport:` refuses with
    `upgrade source key "<key>": the database holds another deployment
    namespace`;
  - every other record goes to `yield`, as in `Enumerate`.

  The scan still refuses when the unprefixed `storage:import:v1` barrier
  exists, as `Enumerate` does.
- `UpgradeValkey` holds the namespace, computed once in `OpenUpgradeValkey`
  (line 35), and the `*unprefixedSnapshotSource`.

### Tests (Valkey on port 56418, database 11)

| Test | What it proves |
|---|---|
| `TestUpgradeValkeyProofSkipsTheInstalledNamespace` | Seeds the 302 unprefixed records. `Enumerate` gives the capture. `OpenImportTarget` + `Claim` + `Import` (the existing storage code) write the 302 records into this deployment's namespace and leave the barrier set (`target.Exists(TransferBarrierKey)` is true). DBSIZE is 605. `Enumerate` now refuses. `EnumerateBesideNamespace` gives exactly the capture. `checkUpgradeClientView` runs before, at records 0, 150, and 301 inside `yield`, and after: one `starport-upgrade` connection, its ID equal to `self`. |
| `TestUpgradeValkeyProofRefusesAnotherDeployment` | Installs two records in this namespace. `OpenValkey` with deployment ID `<this ID>x` writes one key, so the other namespace comes from the existing code. The ID extends this one, so a match on part of the encoded identity would skip it. `EnumerateBesideNamespace` refuses, and the error holds the other key, quoted. |
| `TestUpgradeValkeyProofSeesAChangedSourceKey` | Captures with `Enumerate`, installs the namespace, then changes the unprefixed `account:v1:150`. `EnumerateBesideNamespace` gives a different record set: the same 302 keys, `account:v1:150` with the new value, every other record equal. |

### Acceptance (part 2)

| Criterion | Status | Evidence |
|---|---|---|
| With no namespaced key in the database, it yields exactly the records of `Enumerate`. | met (indirect) | No test calls it on a database with no namespaced key. `EnumerateBesideNamespace` and `Enumerate` read the same inner record transfer. The new filter passes every record whose key does not start with `{starport:`, as the `Enumerate` filter does. `TestUpgradeValkeyProofSkipsTheInstalledNamespace` shows equality with the `Enumerate` capture while the namespace is present. |
| It skips this deployment's namespace and its import barrier, with the existing prefix and barrier code. | met | Same test: 302 namespaced records and the barrier (set by `valkeyTransfer.Claim`, checked with `target.Exists(TransferBarrierKey)`) are skipped. The skip uses `valkeyNamespace`, which `OpenValkey` also uses. No new key or barrier format. |
| It refuses another deployment's `{starport:` key with the key named. | met | `TestUpgradeValkeyProofRefusesAnotherDeployment`; mutation "skip every `{starport:` key" fails it. |
| An unprefixed key changed after the first read gives a different record set. | met | `TestUpgradeValkeyProofSeesAChangedSourceKey`. |
| One connection during the read. | met | `checkUpgradeClientView` inside `yield` of the new method at records 0, 150, 301, and before and after the read. |
| `Enumerate` does not change. | met | `(*UpgradeValkey).Enumerate` and `unprefixedSnapshotSource.Enumerate` have no diff. The part-1 tests pass. |
| A doc comment in the package style that says the `proof` step uses it. | met | `upgrade_connection.go:103–110`. |

### Mutation checks

Each was a temporary edit of `upgrade_connection.go`, restored from a copy
after the run.

| Mutation | Command | Result |
|---|---|---|
| Skip every `{starport:` key instead of this namespace | `go test ./internal/storage -run TestUpgradeValkeyProof -count=1` | exit 1: `TestUpgradeValkeyProofRefusesAnotherDeployment`, "An error is expected but got nil" |
| Remove the namespace skip | same | exit 1: all three `Proof` tests fail |

### Commands (part 2)

All with `GOTOOLCHAIN=go1.27.4 GOWORK=off`. One Valkey from the CI image,
compose project label `su-su7b-connection`, host port 56418. The container was
removed at the end.

| Command | Result |
|---|---|
| `TEST_VALKEY_URL=redis://127.0.0.1:56418 go test ./internal/storage -run UpgradeValkey -count=1 -timeout 120s -v` | pass; 7 tests (10 subtests) |
| `TEST_VALKEY_URL=redis://127.0.0.1:56418 TEST_UNPREFIXED_VALKEY_URL=redis://127.0.0.1:56418/13 go test -race ./internal/storage -count=1 -timeout 600s -json` | pass; 573 pass, 2 skip (`TestRecordTransferRejectsReplacementBackend`, `TestValkeyIncarnationRejectsReplacementBackend`: `TEST_VALKEY_REPLACEMENT_URL` is not set) |
| `TEST_VALKEY_URL=… TEST_UNPREFIXED_VALKEY_URL=…/13 go test ./internal/app -run Unprefixed -count=1 -timeout 600s -v` | pass; 2 pass, 1 skip (`TestUnprefixedMigrationPreservesRecordsAcrossProcessExit` needs PostgreSQL and object storage) |
| `go vet ./internal/storage` | pass |
| `gofmt -l internal/storage` | pass (no output) |
| `make lint` | pass (0 issues) |
| `bash scripts/verify-package-layout.sh` | pass |
| `bash scripts/verify-dependency-direction.sh` | pass (6 passed, 0 failed) |
| `bash scripts/verify-doc-links.sh` | pass |

## Findings that change the plan

- **Decided (part 2): the `proof` step uses `EnumerateBesideNamespace`.**
  Part 1 found that `Enumerate` refuses the namespaced keys that `install-kv`
  writes. The lead chose option (a); see "Part 2". Still open: a fence that
  resumes after `install-kv` digests through `Enumerate` and refuses. SU5
  decides whether a resumed fence uses `EnumerateBesideNamespace` too.
- `Enumerate` (part 1, the unprefixed capture) refuses a `{starport:` key
  without the key in the error. The new method names the key. `Enumerate` did
  not change, as the brief requires.
- `internal/cache` keys are `starport:v1:<id>:cache:…`, without the brace hash
  tag. If the response cache shares the source database, `Enumerate` and
  `EnumerateBesideNamespace` both yield them as unprefixed records, and the
  digest includes them. The census decides if a v1.2.1 source can hold them.
- `EnumerateBesideNamespace` reads the value of each namespaced key before it
  skips it (up to `TransferMaxValueBytes` each), because it reuses the record
  transfer scan without a change to it. After `install-kv` this about doubles
  the bytes that the `proof` step reads.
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
