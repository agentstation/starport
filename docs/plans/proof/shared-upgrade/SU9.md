# SU9 proof: the `starport upgrade` command

Status: **met.** `starport upgrade inspect|run|rollback|finish` calls the SU5
runner through one app composition. On the v1.2.1 fixture, the binary from
`make build` passes each acceptance item: `inspect` writes nothing, an
interrupted `run` resumes to approve, a changed flag refuses, `rollback`
after approve refuses, `finish` before a gateway start refuses, and a
rollback before approve closes the operation. Two items need the lead's
confirmation: the required `--key-reference` flag (finding 1) and the
wiring outside the owned paths (finding 2).

## Environment

- Worktree `.worktrees/su9-cli`, branch `codex/su9-cli`, from
  `origin/codex/su5-compose` at `fca9ea66` (PR #588).
- Compose project `su-su9` with the CI images. PostgreSQL listens on 7971
  and Valkey on 7972. MinIO listens on 7973. The MinIO binary is a separate
  build of `github.com/minio/minio v0.0.0-20250907161309-07c3a429bfed` with
  its own data directory, not the SU5 binary.
- Fixture: the SU1 fixture at `STARPORT_UPGRADE_FIXTURE`. The test reads
  it and writes nothing there. It reads the master key from the fixture
  manifest at run time and gives it to the child process in its environment
  only. No secret is in the repository.
- `GOTOOLCHAIN=go1.27.4 GOWORK=off`.

The binary acceptance test skips as `UNVERIFIED` when the binary variable,
the fixture variable, or a store variable is not set. CI does not set them,
so a green CI run is not evidence for the acceptance items.

## Fail-before

The binary of `fca9ea66` (`go build -o starport-before ./cmd/starport`) has
no `upgrade` command:

```text
$ starport-before upgrade --help
No help topic for 'upgrade'. migrate
exit 2
$ starport-before upgrade inspect --operation x --journal /tmp/x
exit 2
```

## What this lane adds

| Item | Location |
|---|---|
| Command tree and flags | `internal/cli/upgrade.go` `newUpgradeCommand`, `upgradeFlags` |
| Flag binding and checks | `internal/cli/upgrade.go` `upgradeAction` |
| Rotation notice | `internal/cli/upgrade.go` `upgradeRotationNotice` (`run` text output only, before the call) |
| JSON envelope | `internal/cli/upgrade.go` `upgradeEnvelope{command, result}` |
| Partial result and unchanged error | `internal/cli/upgrade.go` `writeUpgradeResult` |
| Store composition | `internal/app/upgrade.go` `openUpgradeStores`, `withUpgradeRunner` |
| Source refusals before any store opens | `internal/app/upgrade.go` `checkUpgradeConfiguration` |
| PostgreSQL client name | `internal/app/upgrade.go` `upgradePostgresURL` |
| Dependencies | `internal/cli/app.go` `InspectUpgrade`, `RunUpgrade`, `RollbackUpgrade`, `FinishUpgrade` |
| Root command entry | `internal/cli/app.go` `newUpgradeCommand(deps, usageError)` |
| Wiring | `cmd/starport/run.go`: four closures that convert the request and call `internal/app` |
| JSON golden files | `internal/cli/testdata/upgrade/{inspect,run,rollback,finish}.json` |

### Command surface

Each subcommand takes these flags:

- `--operation` (required): the stable operation ID. A resume repeats it.
- `--journal` (required): an absolute journal directory outside the stores.
  A relative path exits 2.
- `--key-reference` (required): the recovery reference of the configured
  master key, never its value. A blank value exits 2.
- `--json`: the envelope `{"command": "upgrade <name>", "result": …}`.

`run` also requires `--fence-evidence`. `rollback` accepts it as an option.
`run` and `rollback` bind `key-reference` and `fence-evidence` as
`Request.Flags`. `inspect` and `finish` send no flags.

### Composition

`openUpgradeStores` reads the normal configuration. It reads no new key.

1. It refuses a source that does not keep SQL in PostgreSQL, runtime state
   in Valkey, and files in the object store. It also refuses an empty master
   key. These refusals come before any store opens.
2. It derives the backup encryption with `backupEncryption`, as `backup`
   does.
3. It sets `application_name=starport-upgrade` on the PostgreSQL URL. In the
   keyword form, it appends the keyword. A URL that does not parse gives a
   fixed message that does not hold the URL.
4. It opens the object store, the SQL pool with `SetMaxOpenConns(1)`, and
   Valkey with `storage.OpenUpgradeValkey`, which sets the Valkey client
   name. It does not migrate the SQL schema.
5. It builds `upgrade.Stores` with the deployment ID, the key reference, the
   build version, and the catalog inspector, as SU5's fixture loader does.

`withUpgradeRunner` closes the Valkey client and the SQL pool before the
command returns, on success and on each error. These are the only handles:
`blob.ObjectStore` has no `Close` method, and `recovery.Witness` uses the
SQL pool (its `Close` method closes a recovery record, not a handle).

## Acceptance

The binary test is `internal/app/upgrade_command_test.go`
`TestUpgradeCommandOnReleasedFixture`. It loads the fixture into a new
PostgreSQL database, Valkey DB 0, and a new MinIO bucket for each subtest.
Then it runs the binary as a child process with a clean environment.

| Criterion | Evidence |
|---|---|
| Help lists the flags | `./starport upgrade --help` exit 0 lists the 4 subcommands. `TestUpgradeCommandHelp` checks the flags of each subcommand. |
| 1. `inspect` writes nothing | `inspect --json` exit 0. The digest of the Valkey keys (DUMP SHA-256 and PEXPIRETIME), the `schema_migrations` names, and the object keys with size and ETag is the same before and after: 150 keys, 7 migrations, 4 objects. The journal root stays empty. |
| 2. Interrupted `run` resumes; a changed flag refuses | SIGKILL after 4 of 9 steps (fence, sql-schema, closed-boundary, capture-source done). `run` with the same flags exit 0, status `completed`, 9 steps that end in `approve`. `run` with a different `--fence-evidence` exit 1: `upgrade flags differ from the journal: rerun with the flags of operation "su9-approve"`. |
| 3. `rollback` after approve refuses | exit 1: `upgrade rollback is not available after the commit step: operation "su9-approve" is complete` |
| 4. `finish` before a gateway start refuses | exit 1: `finish upgrade path v1.2: start the gateway on the upgraded stores before upgrade finish: the first catalog publication has not used the approval` |
| 5. Rollback before approve, then the old ID | Second setup: SIGKILL after 4 of 9 steps. `rollback --json` exit 0, status `rolled_back`. `run` with the old ID exit 1: `upgrade operation was rolled back: operation "su9-rollback" is closed. Run "starport upgrade run" again with a new operation ID` |
| `--json` matches the golden schema | `TestUpgradeCommandJSONGolden` (4 subtests) pins each envelope. The binary test also compares each binary JSON output with the golden key paths. |
| Rotation notice before the first step | The interrupted text `run` starts its output with the rotation line. `TestUpgradeCommandText` checks that JSON output has no such line. |
| Refusal error unchanged | `TestUpgradeCommandFailures` (4 subtests): the runner error is the command error, exit 1. |

## Commands

Code commit `64eb7d02`. The store-free rows (`go vet`, the three verify
scripts, and the `cmd/starport` and `internal/cli` suites) ran again on the
record commit, which holds the same code. Each command ran in the worktree with
`GOTOOLCHAIN=go1.27.4 GOWORK=off`. "Store env" is `TEST_POSTGRES_URL`,
`TEST_VALKEY_URL`, `TEST_BLOB_S3_ENDPOINT`, `MINIO_ROOT_USER`,
`MINIO_ROOT_PASSWORD`, and `STARPORT_UPGRADE_FIXTURE` for the `su-su9`
stores.

| Command | Result |
|---|---|
| `make build` | exit 0; `main.version=v1.4.2-87-g64eb7d02` |
| `./starport upgrade --help` | exit 0; lists inspect, run, rollback, finish |
| Store env + `STARPORT_UPGRADE_BINARY=<make build output> go test ./internal/cli ./internal/app -run Upgrade -count=1 -timeout 900s -v` | exit 0; `internal/cli` 8 tests pass (14 subtests); `internal/app` 5 tests pass (7 subtests), including `TestUpgradeCommandOnReleasedFixture` in 21.0 s and the two SU10 local-path tests that the filter also matches |
| `go test ./internal/app -run TestUpgradeCommandOnReleasedFixture -count=1 -timeout 300s -v` without the store env | exit 0; the test skips as `UNVERIFIED` |
| `go test ./cmd/starport ./internal/cli -count=1 -timeout 900s` without the store env | exit 0; `internal/cli` 145 tests pass (210 subtests), 0 skip; `cmd/starport` 63 tests pass (18 subtests), 0 skip |
| `go test ./internal/app -count=1 -timeout 1800s` without the store env (the CI form) | exit 0 in 763.7 s; 265 tests pass (411 subtests), 35 skip |
| `go test ./internal/app -count=1 -timeout 1500s` with the store env | `UNVERIFIED`: the 25 min timeout stopped the run in the existing store test `TestRecoveryActivationExactPendingPhaseRestart`, which was still running subtests. 188 tests passed and 0 failed before the stop. The store tests after the stop have no result. |
| `go vet ./internal/cli ./internal/app ./cmd/starport` | exit 0 |
| `make lint` | exit 0; 0 issues (the first run found one `goconst` issue in `internal/cli/upgrade.go`, fixed with named subcommand constants) |
| `bash scripts/verify-package-layout.sh` | exit 0 |
| `bash scripts/verify-dependency-direction.sh` | exit 0; 6 passed, 0 failed |
| `bash scripts/verify-doc-links.sh` | exit 0 |

The test counts come from `go test -json` output.

## Findings

1. **`--key-reference` is a required flag. The lead must confirm it.**
   The brief names only `--operation` and `--journal`. `upgrade.Stores`
   refuses an empty key reference, and no configuration key holds one. The
   precedent is `starport backup close`, which has the same required flag
   with the same text (`internal/cli/backup.go`). All four subcommands take
   it. `run` and `rollback` bind it in `Request.Flags`, so a resume with a
   different value refuses.
2. **The wiring is in `cmd/starport/run.go`, outside the owned paths.** The
   CLI root entry needs a `Dependencies` value, and `cmd/starport` builds
   it. The change is four closures that only convert the request type and
   call `internal/app`.
3. **The journal root must be owner-only (0700).** The runner refuses a
   journal root with wider permissions: `open upgrade journal root: …
   requires owner-only POSIX permissions`. The first binary run failed for
   this reason. The operator documentation must say it. The command does
   not change the permissions.
4. **`--fence-evidence` is required on `run` and optional on `rollback`.**
   The runner sets `Flags` to nil for rollback and finish, so it does not
   compare rollback flags.
5. **Stderr carries other lines.** Before the error, stderr holds the info
   logs `connected to valkey` and `closed valkey pubsub client`, and the
   AWS SDK line `DEBUG Response has no supported checksum` from the object
   store code with MinIO. The error is the last line.
6. **The runner needs no change.** No store package changed.
