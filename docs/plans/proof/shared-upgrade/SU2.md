# SU2 proof: contract and runner in internal/upgrade

Branch `codex/su2-runner`. Go 1.27.4. Services: PostgreSQL 16.15 and
Valkey 7.2.14 from the CI fixture images, in the lane's own compose project.

## Fail-before

Command, with the package entry added to `TestApprovedInternalPackageLayout`
and no `internal/upgrade` directory:

```bash
go test ./internal/architecture -run '^TestApprovedInternalPackageLayout$' -count=1 -timeout 3m
```

Exit 1: `read approved package ".../internal/upgrade": open ...: no such file or directory`.

The plan says that the layout test fails before the entry is added. That is
not exact. The test checks only the packages that it lists, so a new package
without an entry passes. The test fails when the entry exists and the package
does not, as above.

## What the package owns

- `upgrade.go`: `Fingerprint` (migration set, recovery state, namespaced
  keys, layout receipt), `Request`, `Result`, the errors, and `Runner` with
  `Run` and `Rollback`.
- `path.go`: `Step` (Inspect, Apply, Verify), `Path` (more than one source
  fingerprint, a commit step, an optional rollback), `Registry`, the
  production table `registered` (empty), and the `Operation` view that a step
  receives (`Flag`, `Evidence`, `Bind`, `Directory`).
- `journal.go`: the private journal.
- `fence.go`: `CheckFence` and `DigestKeyspace`.

## Journal rules

The journal follows the rules of `catalog.RuntimeMigration` and calls the same
`productfiles` functions, with one deviation in the directory key (below):

- The root is an absolute, clean operator path outside the stores.
- The operation directory is `<root>/starport-upgrade/<hex sha256(operation ID)>`.
- `operation.json` binds the operation ID, path ID, source fingerprint, and
  flags. It is published once with compare-and-publish (absent before).
- `progress.json` holds the status, the step results, and the bound values.
  Each change is a compare-and-publish of the previous bytes.
- Each open calls `RecoverPublications` first. A lookup creates no directory.
- Both files decode strictly (unknown members refuse).

Deviation: `RuntimeMigration.storeReceiptKey` hashes the product, deployment,
instance, and operation ID. This journal hashes the operation ID only, and
`operation.json` binds no store or deployment identity. The upgrade package
has no deployment identity input, and adding one changes the `Request` that
SU4 and SU5 fill. So the same operation ID and journal root used against
other stores opens the first journal. A running operation with done steps
then refuses, because each done step must inspect as done on the new stores.
A completed operation returns `completed` and reads no store.

The operation-ID rule is `recovery.RestoreOperation.Validate`: 1–128 bytes,
not blank, no control characters. The Starmap rule that
`RuntimeMigration` uses is not exported, and the CLI applies no other rule.
I chose the existing Starport rule so that the package adds no second rule.

## Resume rules

1. A new operation observes the fingerprint and selects the one path that
   accepts it. An unknown fingerprint refuses before any write.
2. A resume requires the journal's flags exactly.
3. Until the journal records the first step as done, the stores must still
   show the journal's source fingerprint. So a path's first step must change
   no fingerprint field. The v1.2 path meets this: its first step is `fence`.
4. A step that the journal records as done must inspect as done again, with
   equal evidence when the step reports evidence.
5. A step that inspects as done and has no journal record is verified and
   recorded, not applied again.
6. The runner stops at the first refusal and records it. A rerun inspects
   that step again.
7. `Rollback` refuses after the commit step (journal record or inspection).
   It runs the path's rollback, then records the terminal `rolled_back`
   status. A resume of that operation refuses with "Start the upgrade again
   with a new operation ID", with any flags. The runner reads the terminal
   status before it compares flags. The message names no command, because
   the command name waits for Q4.

## Fence rules

- Valkey: CLIENT INFO and CLIENT LIST on the tool's one connection. The
  tool's entry is found by connection ID only. The connection name must be
  `starport-upgrade`. Any other client on the same database index refuses,
  including one named `starport-upgrade` and other pooled connections of the
  tool. Replica links are not exempt.
- PostgreSQL: one query on the tool's session. The `application_name` must
  be `starport-upgrade`. Any other `client backend` session on the same
  database refuses. A role without `pg_read_all_stats` reads a NULL
  `backend_type` and `application_name` for another role's session, so a
  NULL `backend_type` also refuses. A background worker of another role on
  the database then refuses too. That error is in the safe direction.
  `TestFenceRefusesPostgresSessionOfAnotherRole` runs the tool as a plain
  role. With the earlier predicate (`backend_type = 'client backend'` only),
  that test failed: the fence passed with the other role's session open.
- The keyspace digest is order-independent, counts a repeated identical
  record once, and refuses a key with two values. It covers the expiry time.
- Both client checks run before and after the digest.

## Commands and results

| Command | Result |
|---|---|
| `TEST_POSTGRES_URL=… TEST_VALKEY_URL=… go test -race -count=1 -v -timeout 10m ./internal/upgrade ./internal/architecture` | pass, 38 top-level tests (30 upgrade, 8 architecture), 58 with subtests, 0 skipped |
| `go test -count=1 -v ./internal/upgrade` with no service URLs | pass, 22 pass, 8 skip as `UNVERIFIED` (fence service tests) |
| `go vet ./internal/upgrade ./internal/architecture` | pass |
| `make lint` | pass, 0 issues |
| `bash scripts/verify-package-layout.sh` | pass |
| `bash scripts/verify-dependency-direction.sh` | pass, 6 of 6 |
| `bash scripts/verify-doc-links.sh` | pass |

A mutation check made the runner apply a step that inspects as done. The
kill test failed at `applied:fence`, `applied:convert`, and
`applied:commit`, and passed again after the restore.

## Acceptance

| Criterion | Result | Evidence |
|---|---|---|
| A runner killed after each step resumes to the same end state | Met | `TestRunnerResumesAfterKillAtEachStep`: a child process exits at six points (after Apply and Verify, and after the journal record, of each step). The resume equals an uninterrupted run, with no repeated Apply. |
| A changed fingerprint or flag on resume refuses | Met, with a scope | `TestRunnerRefusesChangedFingerprintBeforeFirstStep`, `TestRunnerRefusesChangedFlagsOnResume`, `TestRunnerRefusesStoreThatDivergesFromJournal`. Scope: before the first done step, the runner compares the whole fingerprint. After it, an outside fingerprint change refuses only when a done step's `Inspect` sees it. |
| An unknown fingerprint refuses with no store change | Met | `TestRunnerRefusesUnknownFingerprintWithoutWrites`: store bytes equal, no journal root |
| A second connected Valkey client refuses the fence | Met | `TestFenceRefusesSecondValkeyClient` on a real Valkey, including a client with the name `starport-upgrade` |
| Rolled-back resume names a new operation ID | Met | `TestRollbackClosesOperation` |
| A path accepts more than one fingerprint | Met | `TestPathAcceptsEachDeclaredFingerprint` |
| Another PostgreSQL session refuses the fence | Met | `TestFenceRefusesOtherPostgresSession` and `TestFenceRefusesPostgresSessionOfAnotherRole` on a real PostgreSQL |
| The production registry is empty | Met | `TestProductionRegistryIsEmpty` |

## Findings for later tasks

- `internal/storage` names every Valkey connection `starport`
  (`valkey_connection.go`) and has no client-list call.
  `OpenUnprefixedValkeySnapshotSource` opens its own client, which the fence
  counts as a second client. A production fence adapter must read the client
  lists and the keyspace on one connection named `starport-upgrade`. No task
  owns that storage change yet.
- valkey-go keeps the RESP3 verbatim prefix `txt:` on CLIENT INFO and CLIENT
  LIST replies. The adapter must remove it. The fence refuses the raw reply.
- valkey-go opens four pipeline connections by default. The adapter must set
  one (`PipelineMultiplex: -1`).
- Expiring unprefixed keys change the keyspace digest when they expire, so
  the `proof` step's digest equality can fail on a live keyspace.
- The fence counts clients on its own database index only, as the plan says.
  A client on another index can select the database later. Only the
  credential rotation (Q6) closes that risk.
- CI does not run `internal/upgrade` with `TEST_VALKEY_URL` and
  `TEST_POSTGRES_URL` set. The fence tests skip there (SU11). The CI Valkey
  health check runs `valkey-cli ping`. Each ping is a short client on
  database 0, so a fence test on database 0 can refuse during a health
  check. These tests use database 5.
- SU5: the first step of a path must change no fingerprint field. Until the
  journal records that step, a resume compares the source fingerprint, so a
  process exit after a first step that changes the fingerprint blocks every
  resume. The v1.2 `fence` step meets this rule.
- SU5: there is no `register` function. A path file appends its `Path` to
  `registered` in an `init` function, and `Registered` validates the table.
- The journal key has no deployment identity (see "Journal rules"). If the
  plan requires it, a later task adds a deployment identity to `Request`, the
  key, and `operation.json`.
