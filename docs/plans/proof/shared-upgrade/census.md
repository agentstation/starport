# SU1 census: v1.2.1 source stores

Task SU1 of the shared-upgrade plan. Baseline: `origin/main` at `2d3b5d77`.
Source build: tag `v1.2.1` (`5e437a2b`), built with Go `go1.27.4`.

This file records the evidence for each hypothesis, the decision for each
key prefix, and the budgets and limits that the fixture holds.

## Test environment

| Store | Version | Address |
|---|---|---|
| PostgreSQL | 16.15 (`ghcr.io/agentstation/fixtures/postgres@sha256:f1c3376c…`) | `127.0.0.1:55431` |
| Valkey | 7.2.14 (`ghcr.io/agentstation/fixtures/valkey@sha256:9acdf6f0…`) | `127.0.0.1:56391` |
| MinIO | `github.com/minio/minio@v0.0.0-20250907161309-07c3a429bfed` (from `scripts/build-recovery-object-store.sh`) | `127.0.0.1:59001`; bucket `su1` for the gate tests, bucket `upgrade-source` with prefix `fixture` for the fixture builder |

The fixture builder also uses `127.0.0.1:59003` for the provider stub and
`127.0.0.1:59004` for the gateway, under compose project `su-su1-fixture`.

Binaries:

- `starport-v121`: `go build ./cmd/starport` in a temporary worktree at
  tag `v1.2.1`.
- `starport-cur`: `go build ./cmd/starport` at `2d3b5d77`.
- `su1probe`: an untracked probe in the current tree. It calls only current
  writers: `sqlstore.DB.Migrate`, `blob.ObjectStore.Stat` (which writes the
  layout receipt on an empty prefix), `account.Repository.Create` and
  `presets.Repository.Create`. Its source is in
  [Probe source](#probe-source).
- `su1probe-v121`: an untracked probe in the v1.2.1 tree. It calls only the
  v1.2.1 `identity` repositories. v1.2.1 has no API route that creates a
  user (users come only from an identity provider sign-in), so the user and
  membership evidence for H3 is at the repository level, not the API level.
- `su1fs-v121` and `su1fsget`: two untracked H5 probes. The first calls the
  v1.2.1 `blob.Filesystem.Put`, and the second calls the current
  `blob.Filesystem.Get`.

v1.2.1 configuration facts that the fixture depends on:

- v1.2.1 cannot select a Valkey database. `OpenValkey` reads `config.DB`,
  which has no environment variable, and a `redis://host:port/N` URL fails
  with `lookup tcp/56391/N: unknown port`. Every v1.2.1 run uses database 0.
- v1.2.1 creates teams only when an identity provider is configured. The
  fixture sets `STARPORT_IDENTITY_OAUTH_GITHUB_CLIENT_ID` and
  `STARPORT_IDENTITY_OAUTH_GITHUB_CLIENT_SECRET` to placeholder values. No
  sign-in runs.

## Source seed for the gate tests

The gate tests (H3, H6) use a small seed, written through the v1.2.1 API
against PostgreSQL database `probe1`, Valkey database 0, and object prefix
`probe1`:

| Object | Request | Limits |
|---|---|---|
| Account `acct-alpha` | `POST /api/v1/admin/accounts` | spend 5000000000/month, tokens 1000000/day, stored_bytes 10485760, outstanding_jobs 3 |
| Key `alpha-key` | `POST /api/v1/admin/keys` | spend 1000000000/day |
| File `file-ac9ff77b058049968b14d7360f22d0d9` | `POST /v1/files` (18 bytes) | object `probe1/9759f48259184fb5b267b79a8deb8ae0` |
| Team `team-alpha` (`44f33ef5-…`) | `POST /api/v1/admin/teams` | budget 2000000000/month |
| Grant `acct-alpha` to `team-alpha` | `POST /api/v1/admin/account-grants` | |
| Preset `probe-preset` | `POST /api/v1/presets` | |

After the seed: `schema_migrations` holds 0001–0007. The tables are
`account_grants`, `account_templates`, `audit_log`,
`incident_transitions`, `schema_migrations`, `sqlstore_meta`,
`team_memberships`, `teams`, and `users`. I saved the clean state as
`CREATE DATABASE probe1_src TEMPLATE probe1` and copied the 14 Valkey keys
to database 1 with `COPY key key DB 1`. Each scenario below starts from its
own copy.

## H3: v1.2.1 runs on the forward-migrated schema — CONFIRMED

Setup on database `h3` (`CREATE DATABASE h3 TEMPLATE probe1_src`) and
object prefix `h3` (a copy of the seed object):

| Step | Command | Exit | Result |
|---|---|---|---|
| 1 | `su1probe migrate postgres://…/h3` | 0 | `schema_migrations`: 7 names before, 15 after (0001–0015) |
| 2 | `starport-cur backup close --json` | 0 | `{"DeploymentID":"local","Epoch":1,"Open":false}`; row `local\|1\|0\|\|\|0` |
| 3 | `su1probe receipt h3` | 1 | `blob: existing objects require explicit layout migration` (current code refuses the populated prefix) |
| 4 | `su1probe receipt h3-receipt-src` | 0 | current code writes `.starport/layout` = `starport-blob-sha256-v1\n` on an empty prefix |
| 5 | S3 copy `h3-receipt-src/.starport/layout` to `h3/.starport/layout` | HTTP 200 | `su1probe receipt h3` now exits 0 |

Then `starport-v121 serve` on `h3` with `STARPORT_FILES_SWEEP_INTERVAL=2s`:

| Exercise | Result |
|---|---|
| `GET /api/v1/admin/accounts` | 200, lists `acct-alpha` |
| `POST /api/v1/admin/accounts` `acct-h3` | 201 |
| `GET /api/v1/admin/users` | 200 |
| `POST /api/v1/admin/teams` `team-h3` | 201 |
| `DELETE /api/v1/admin/teams/{id}` | 200 |
| `DELETE /api/v1/admin/accounts/acct-h3` | 200 |
| `GET /api/v1/admin/audit` | 200, new rows `account.create`, `team.create`, `team.delete`, `account.delete` |
| `GET /v1/files/{seed file}/content` | 200, seed bytes |
| `POST /v1/files` | 200, new object `h3/26f99ca884c249d69bd6916daeae254c` |
| `GET /v1/files`, `GET /v1/files/{id}/content` | 200, both files listed, bytes match |
| `DELETE /v1/files/{id}` | 200, object removed |
| Wait 6 s (three sweep intervals) | `h3/.starport/layout` still present |
| Restart, `GET /api/v1/admin/teams`, `POST /api/v1/admin/accounts` `acct-h3b` | 200, 201 |
| `su1probe-v121` (v1.2.1 `identity` repositories) | user create, membership add, membership remove, user delete, user create (kept), membership add (kept): all `ok`, exit 0 |
| `POST /api/v1/admin/account-grants` (user grant) | 201 |
| `POST /api/v1/admin/account-templates` `tmpl-h3` | 201 |

End state after every stop:

- `SELECT count(*) FROM schema_migrations` = 15.
- `catalog_recovery` = `local|1|0|||0` (closed, epoch 1).
- `h3/.starport/layout` = `starport-blob-sha256-v1\n`.
- `users.directory_user_key` is NULL for the v1.2.1 user.
- `audit_log`: 12 rows, all `seq = 0` (no chain head exists).
- `serve.log`: 0 lines at level warn, error, fatal, or panic.

The v1.2.1 file sweep cannot remove the receipt. `files.Service.Sweep`
reads file records only and never lists the bucket
(`v1.2.1:internal/files/service.go:390`).

Every v1.2.1 SQL insert names its columns
(`v1.2.1:internal/identity/repository.go:135,314,468,568`,
`internal/audit/repository.go:84`,
`internal/account/template_repository.go:78`). The columns that 0014 and
0015 add are nullable or have defaults.

### H3 side finding: team budget origins after a rollback

Migration 0011 backfills `team_budget_origins` once, for the teams that exist
when it runs. v1.2.1 does not write this table. A team that v1.2.1 creates
after a rollback has no origin row:

```text
$ psql -d h6r -c 'select t.id, o.team_id is not null from teams t left join team_budget_origins o on o.team_id=t.id'
44f33ef5-7a94-4e6f-bf38-10350f78c531|t     (created before migrate)
4b628d3a-005e-47ec-a079-66552eb3bb60|f     (created by v1.2.1 after rollback)
```

The current capture refuses this state (see H6, rollback variant). This
affects the plan's rollback text: "the rolled-back fingerprint … is a second
source fingerprint that the v1.2 path accepts". `Migrate` cannot repair it,
because 0011 is already applied.

## H6: backup create accepts a namespaced capture at closed epoch 1 — CONFIRMED

What I built: the namespaced records come from `su1probe seed-ns`. It opens
`storage.Open` with Valkey and deployment ID `local`, then calls
`account.Repository.Create(acct-ns)` with no limits and
`presets.Repository.Create(ns-preset)`. These five keys result:

```text
{starport:v1:bG9jYWw:}kv:account:v1:account:YWNjdC1ucw
{starport:v1:bG9jYWw:}kv:budget:v1:holder:cb8a4e46…
{starport:v1:bG9jYWw:}kv:presets:v1:name:bnMtcHJlc2V0
{starport:v1:bG9jYWw:}kv:presets:v1:revision:bnMtcHJlc2V0:00000000000000000001
{starport:v1:bG9jYWw:}kv:authorization:v1:revision
```

No key holds `recovery:authority:v1`. The SQL boundary comes from
`starport-cur backup close` (`Witness.Initialize`, epoch 1, closed). No
catalog generation exists in any store.

Each `backup create` ran with `--operation <id> --fencing-evidence
su1-h6-stopped --key-reference su1-fixture-master-key --json`.

| Variant | SQL | Valkey | Object prefix | Exit | Result |
|---|---|---|---|---|---|
| Clean | new database `h6c`, `su1probe migrate`, `backup close` | database 2: namespaced keys only | `h6c`, empty | 0 | `recovery_epoch` 1, `kv_records` 5, `artifacts` 6, `account_records` 1, `budget_records` 1 |
| Coexistence a | `h6x` = `probe1_src` + migrate + close | database 3: the 13 v1.2.1 keys + namespaced keys | `h6x`: v1.2.1 object, no receipt | 1 | `blob: existing objects require explicit layout migration` |
| Coexistence b | same | same | `h6x`: + receipt | 1 | `blob: backup found an unsupported object address` |
| Coexistence c | same | same | `h6x`: receipt only (flat object removed) | 0 | `recovery_epoch` 1, `kv_records` 5; identity `teams` 1, `grants` 1, `missing_grant_accounts` 1, `unknown_budget_histories` 1 |
| Rollback a | `h6r` = `h3` after v1.2.1 created `team-rb` | database 4: namespaced keys | `h6r`: receipt only | 1 | `captured identity reference is invalid` |
| Rollback b | `h6rb` = `h6r` + the 0011 backfill `INSERT` | same | same | 0 | identity `budget_origins` 2, `teams` 2 |
| Rollback c | `h6rc` = `h3` after the user, membership, user grant, and template writes | same | same | 1 | `captured identity reference is invalid` |
| Rollback d | `h6rc` + the 0011 backfill `INSERT` | same | same | 0 | identity `users` 1, `memberships` 1, `grants` 2, `missing_grant_accounts` 2; `account_templates` 1 |

Database 3 held 13 v1.2.1 keys, not 14, because one rate-limit key expired
before the copy.

Conclusions:

1. The inspectors accept a namespaced capture at a closed epoch-1 record
   with no KV authority record and no catalog. The unprefixed v1.2.1 keys
   in the same database do not affect the namespaced capture.
2. The coexistence refusals come from the file layout only (SU6).
3. The rollback refusal comes from one cause: a team without a
   `team_budget_origins` row (`internal/identity/recovery.go:99`,
   `!origin.Valid`). The 0011 backfill alone removes it. Users,
   memberships, grants, templates, and v1.2.1 audit rows do not cause a
   refusal.
4. Capture reports `missing_grant_accounts` and `unknown_budget_histories`
   as counts, not as refusals. A grant that names an account outside the
   namespaced records passes capture.

## Fixture builder

```sh
bash scripts/build-upgrade-source-fixture.sh --out DIR [--keep]
```

The builder makes a temporary `git worktree` at tag `v1.2.1`, builds the
release and a fixture tool inside that module, and starts PostgreSQL,
Valkey, MinIO, a provider stub, and the v1.2.1 gateway. Then
`scripts/upgrade_source_seed.sh` writes every record through the v1.2.1 HTTP
API. The builder stops the gateway, dumps the three stores into `DIR`,
removes the worktree and the stores, and prints the fixture digest. The
script header lists the output files and the port variables.

The raw dumps differ between runs, because v1.2.1 writes random IDs, random
nonces, and wall-clock times. The digest is the SHA-256 of
`projection.txt`, a canonical projection that:

- replaces each generated ID with its shape (`<api-key>`, `<uuid>`,
  `<request-id>`, `<job>`, `<n>`), both in key names and in values;
- replaces each time with `<time>` and drops the measured durations
  (`latency_ms`, `routing_ms`, `overhead_ms`, `duration_ms`), because v1.2.1
  omits a zero duration;
- replaces `encrypted_credential` with its decoded length, because AES-GCM
  uses a random nonce;
- records the catalog generation as the hash of its canonical document,
  joined from its chunks, because the first chunk holds the generation and
  validation times;
- keeps the TTL class (`persistent` or `expiring`) of each key, not the TTL;
- sorts the canonical lines of each object before it hashes them, because
  v1.2.1 writes the batch output lines in completion order.

A run that crosses 00:00 UTC splits the usage counters over two day windows
and gives a different digest.

The provider stub address is part of the fixture catalog, so the digest
depends on `UPGRADE_FIXTURE_STUB_PORT`. The raw `kv.jsonl` holds the build
host name inside the request IDs; the projection masks it.

### Verification

```sh
export UPGRADE_FIXTURE_PROJECT=su-su1-fixture UPGRADE_FIXTURE_POSTGRES_PORT=55431 \
  UPGRADE_FIXTURE_VALKEY_PORT=56391 UPGRADE_FIXTURE_MINIO_PORT=59001 \
  UPGRADE_FIXTURE_STUB_PORT=59003 UPGRADE_FIXTURE_GATEWAY_PORT=59004 \
  UPGRADE_FIXTURE_MINIO=<prebuilt minio>
bash scripts/build-upgrade-source-fixture.sh --out "$TMPDIR/fx"   # twice
```

| Run | Exit | Digest |
|---|---|---|
| 1 | 0 | `sha256:8bd060e2130fbaf782394734dd033c5a5123d904d090f2ae932ee21fc514a1fb` |
| 2 | 0 | `sha256:8bd060e2130fbaf782394734dd033c5a5123d904d090f2ae932ee21fc514a1fb` |

`diff` of the two `projection.txt` files (185 lines each) is empty. Each run
took about 25 s with a warm Go build cache. Both runs wrote the batch output
with line `fixture-b` first. The kept fixture (`--keep`, used for the
evidence below) wrote `fixture-a` first, and `fixture-tool project` on it
gives the same digest. Each run
dumped 150 keys. The stub served `chat ok` 5, `chat unavailable` 1,
`video submit` 2, `video poll` 2, and `video content` 1, and no unmatched
request.

### What the fixture holds

Valkey database 0 after the stop (150 keys; 144 after the expiring keys
lapse):

| Prefix | Keys | Content |
|---|---|---|
| `account:v1:` | 3 | accounts `acct-alpha`, `acct-beta`, `default` |
| `authmode:v1:` | 1 | mode `required` |
| `batches:v1:account:` | 1 | one completed batch of 2 lines |
| `catalog:runtime:lease` | 1 | the catalog runtime lease, persistent |
| `catalog_candidate_generation:v1:` | 1 | the candidate pointer |
| `catalog_generation:v1:` | 46 | `current`, `index`, one generation, 43 chunks |
| `credentials:v1:` | 2 | shared scope (2 credentials), BYOK scope of `acct-beta` |
| `extraction:` | 1 | the PDF text of the document chat |
| `files:v1:account:` | 3 | `notes.txt`, the batch input, the batch output |
| `identity:v1:` | 10 | 4 keys, 4 hash indexes, the collection, the initial marker |
| `jobs:v1:account:` | 2 | one completed video, one in progress |
| `limits:v1:outstanding_jobs:` | 1 | `acct-alpha`, plain integer `1` |
| `limits:v1:stored_bytes:` | 1 | `acct-alpha`, plain integer `1244` |
| `presets:v1:` | 3 | `su1-preset`: name record, revisions 1 and 2 |
| `provider-health:instance:` | 1 | deepinfra health after the 503 chat, about 60 s TTL |
| `provider-latency:instance:` | 1 | deepinfra latency, about 60 s TTL |
| `ratelimit:v1:subject:` | 4 | one window per key, about 60 s TTL |
| `response:` | 5 | response cache entries, 1 h TTL |
| `usage:v1:` | 63 | 9 usage records, 54 aggregate counters |

PostgreSQL holds migrations 0001–0007 and the tables `account_grants`,
`account_templates`, `audit_log`, `incident_transitions`,
`schema_migrations`, `sqlstore_meta`, `team_memberships`, `teams`, and
`users`. Task SU3 owns the SQL source. The object prefix `fixture` holds 4
flat objects with 32-hex names: `notes.txt` (26 bytes), the batch input
(308), the batch output (910), and the video asset (24).

### Fixture deviations

- No users and no memberships. v1.2.1 has no route that creates a user. The
  H3 repository probe covers users (see H3).
- No key is attributed to a team. An admin-created key has no `team_id`, and
  only an identity sign-in attributes a key. So the team has a budget but no
  team-scope usage counter.
- The extraction cache is written although routing refuses the document chat
  (HTTP 400). v1.2.1 reads the document before it plans the route.
- Each charged chat records `attempts` 2, but the stub saw one request per
  chat (`chat ok` 5), so the first attempt did not reach the provider. I did
  not find its cause.
- The `acct-beta` chat records `credential_source` `shared`, not BYOK,
  although `acct-beta` has a BYOK credential for deepinfra.
- `stored_bytes` counts the three file records (26 + 308 + 910 = 1244). It
  does not count the 24-byte video asset.

## Fail-before: `backup create --unprefixed-valkey` on the fixture

The kept fixture (`--keep`) supplied the stores. Each run used
`starport-cur backup create --unprefixed-valkey --destination <dir>
--operation su1-<name> --fencing-evidence su1-fb-stopped --key-reference
su1-fixture-master-key --json`, the fixture master key, and Valkey database
6 (`COPY` of every fixture key from database 0, with its TTL). Database 7
holds the same copy with `PERSIST` on each key, so no key expires (150
keys); databases 8, 9, and 10 start from database 7. Database `fb0` is a copy of the v1.2.1
database. Database `fb` is a copy after `su1probe migrate` and
`starport-cur backup close` (exit 0, row `local|1|0|||0`).

| Layer | SQL | Object prefix | Exit | First refusal |
|---|---|---|---|---|
| 0 | `fb0` (v1.2.1 schema) | `fixture` | 1 | `read catalog recovery record: ERROR: relation "catalog_recovery" does not exist (SQLSTATE 42P01)` |
| 1 | `fb` | `fixture` (4 flat objects, no receipt) | 1 | `blob: existing objects require explicit layout migration` |
| 1b | `fb` | `fb-flat` (4 flat objects + receipt) | 1 | `blob: backup found an unsupported object address` |
| 2 | `fb` | `fb-rcpt` (receipt only) | 1 | `recovery reference check failed for record a62e4906…: jobs: batch record is invalid` |

**The first refused Valkey prefix is `batches:v1:account:`** (record
`a62e4906…` is `sha256` of the batch key). To find every refused prefix, I
repeated layer 2 on database 8 and deleted each refused family before the
next run (`for k in $(valkey-cli -n 8 --scan --pattern '<prefix>*'); do valkey-cli
-n 8 del "$k"; done`):

| Round | Refused prefix | Error |
|---|---|---|
| L1 | `batches:v1:account:` | `jobs: batch record is invalid` |
| L2 | `files:v1:account:` | `files: file record is invalid` (`52c62c2e…`) |
| L3 | `jobs:v1:account:` | `jobs: job record is invalid` (`556260d6…`) |
| L4 | `limits:v1:outstanding_jobs:` | `outstanding job ownership requires recovery` (`c1a607a9…`) |
| L5 | `limits:v1:stored_bytes:` | `stored byte history requires recovery` (`07be9892…`) |
| L6 | none | exit 0 |

The L6 report: `kv_records` 142, `account_records` 3, `account_templates`
1, `unknown_account_budget_histories` 3; gateway keys `keys` 4,
`hash_indexes` 4, `unknown_budget_histories` 1; identity `teams` 1,
`grants` 1, `budget_origins` 1, `users` 0, `unknown_budget_histories` 1;
`credential_records` 2, `credential_values` 3 (decrypted with the master
key). The catalog records passed `catalog.InspectCapturedCatalog`.

## H1: the current strict decoders accept v1.2.1 records — REFUTED for files, jobs, and batches

Database 9 holds each fixture key under the namespaced name
`{starport:v1:bG9jYWw:}kv:<v1.2.1 key>` (`valkey-cli -n 7 copy "$k"
"{starport:v1:bG9jYWw:}kv:$k" db 9` for each key of database 7). The probe
reads each prefix through its current repository:

```text
$ su1probe read-ns redis://127.0.0.1:56391/9 <the 5 response keys>
account:v1:          ok    3
identity:v1:         ok    4
credentials:v1:      ok    2
presets:v1:          ok    1
authmode:v1:         ok    1
files:v1:account:    FAIL  unsupported schema 1
jobs:v1:account:     FAIL  unsupported schema 1
batches:v1:account:  FAIL  unsupported schema 1
usage:v1:            ok    8
response:            ok    5
exit 1
```

The `usage:v1:` line also ran the day, week, and month totals for both
account scopes. The current schema versions are files 5, jobs 6, and
batches 5; v1.2.1 writes 1 for each. Field comparison of the v1.2.1 and
current record types shows that the current records only add fields:

- files: `metered`, `output_bound`, `output_digest`, `output_identity`,
  `output_published`.
- jobs (24 fields): `admin_decision`, `asset_digest`, `asset_pending`,
  `asset_recovery_status`, `catalog_generation`, `correction_applied`,
  `correction_head`, `correction_reported`, `late_provider_evidence`,
  `measurement`, `native`, `native_asset_bound`,
  `native_asset_content_type`, `native_asset_digest`, `native_asset_key`,
  `native_receipt_key`, `native_retention`, `notification_attempted_at`,
  `reporting_expired_at`, `reservation_id`, `slot_id`, `slot_released`,
  `submission_pending`, `valuation`.
- batches: `authorization`, `claimed_lines`, `results_released`,
  `run_finished`, `slot_id`, `slot_released`, `stored_bytes_bound`.

Accounts, keys, credentials, presets, and the auth mode decode. Accounts and
keys still carry unknown budget histories (L6), which SU4b owns.
`SemanticKeyVersion` 6, `RecordSchemaVersion` 1, and `KeyPrefixExtraction`
are the same in both releases.

## H2: `limits:v1:outstanding_jobs:` passes jobslots inspection — REFUTED

Database 10 holds the 3 account keys and
`limits:v1:outstanding_jobs:acct-alpha` = `1` (the v1.2.1 plain integer).

| Run | Exit | Result |
|---|---|---|
| `backup create` with the counter | 1 | `outstanding job ownership requires recovery` |
| `backup create` without the counter | 0 | |

`jobslots.VerifyRecoveryRecord` requires the JSON counter `{version,total}`
and one claim record for each slot.

## H4: v1.2.1 catalog records pass `InspectCapturedCatalog` — CONFIRMED, with no fleet head

The L6 capture (exit 0) holds `catalog_generation:v1:current`, `index`, the
generation, its 43 chunks, and `catalog_candidate_generation:v1:current`.
The inspector decodes the generation and the payload, checks each chunk
digest, and checks the history with `RejectUnknownMembers`.

v1.2.1 writes no `catalog:fleet:` key (`jq 'select(.key|startswith("catalog:fleet"))'
kv.jsonl` prints nothing), so the copied records give no fleet head. Q1 and
SU8 stay open unless SU4e builds one.

`catalog:runtime:lease` is persistent in v1.2.1 (PTTL -1) and the key and
the lease code (`internal/catalog/lease.go`) are the same in both releases.

## H5: the filesystem store needs the same layout receipt — REFUTED

The layout receipt is an object-store rule only.
`checkPopulatedLayout` is a method of `*ObjectStore`
(`internal/blob/populated_claim.go:116`), and its callers are
`populated_claim.go:109` and `:261`. The filesystem store writes no receipt.
Both releases put the bytes of key `k` at
`objects/<h[0:2]>/<h[2:4]>/<h>`, `h = sha256(k)`
(`v1.2.1:internal/blob/filesystem.go:67`, current
`internal/blob/filesystem.go:103` through `blobAddress`).

```text
$ su1fs-v121 $T/h5-fs 0123456789abcdef0123456789abcdef; echo put-exit=$?
put-exit=0
$ find $T/h5-fs -type f
objects/3e/b1/3eb1bd439947eb762998e566ccc2e099c791118b2f40579cc4f7da2b5061b7f9
$ su1fsget $T/h5-fs 0123456789abcdef0123456789abcdef; echo get-exit=$?
"v1.2.1 file bytes\n"
get-exit=0
```

The current `NewFilesystem` checks for an activation barrier only when
`.starport` exists under the root, and v1.2.1 never writes it.

The current release refuses the filesystem backend for a shared deployment:

```text
$ STARPORT_FILES_BACKEND=filesystem STARPORT_FILES_PATH=$T/h5-fs \
    starport-cur backup create --unprefixed-valkey … ; echo exit=$?
shared storage requires object storage for file bytes
exit=1
```

The rule is `internal/config/storage_recipe.go:14` (added in #386, after
v1.2.1). A v1.2.1 deployment with Valkey and filesystem bytes, or with
Valkey and SQLite, cannot start the current release. The plan must state
that the shared path requires PostgreSQL and object storage in the source,
or move the bytes first.

## Prefix decisions

"Copy" moves the record unchanged into the namespace. "Convert" needs an
`Upgrade*` function. "Drop" leaves the record behind.

| Prefix | Decision | Owner | Reason | Evidence |
|---|---|---|---|---|
| `account:v1:` | copy | — (SU4b adds histories) | decodes; capture counts 3 budget histories as unknown | H1 `ok 3`; L6 `unknown_account_budget_histories` 3 |
| `authmode:v1:` | copy | — | decodes | H1 `ok 1` |
| `batches:v1:account:` | convert | SU4c | schema 1, current 5 | H1 `FAIL`; L1 |
| `catalog:runtime:lease` | drop | — | persistent, names the stopped v1.2.1 holder | PTTL -1; H4 |
| `catalog_candidate_generation:v1:` | copy | SU4e | passes the inspector | H4, L6 |
| `catalog_generation:v1:` | copy | SU4e | passes the inspector; no fleet head | H4, L6 |
| `credentials:v1:` | copy | — | decodes; 3 values decrypt | H1 `ok 2`; L6 `credential_values` 3 |
| `extraction:` | drop | — | a document text cache; the gateway rebuilds it | PTTL 3597896 (1 h) |
| `files:v1:account:` | convert | SU4d | schema 1, current 5 | H1 `FAIL`; L2 |
| `identity:v1:` | copy | — (SU4b adds histories) | decodes; capture counts 1 budget history as unknown | H1 `ok 4`; L6 gateway keys `unknown_budget_histories` 1 |
| `jobs:v1:account:` | convert | SU4c | schema 1, current 6 | H1 `FAIL`; L3 |
| `limits:v1:outstanding_jobs:` | convert | SU4c | plain integer; current needs the JSON counter and claims | H2; L4 |
| `limits:v1:stored_bytes:` | convert | SU4a | plain integer; current needs a byte history | L5 |
| `presets:v1:` | copy | — | decodes, both revisions | H1 `ok 1` (`Get("su1-preset")`) |
| `provider-health:instance:` | drop | — | runtime state; expires about 60 s after the stop | PTTL 59799 |
| `provider-latency:instance:` | drop | — | runtime state; expires about 60 s after the stop | PTTL 57706 |
| `ratelimit:v1:subject:` | drop | — | the window expires within 60 s | PTTL 55805–59621 |
| `response:` | drop | — | a cache (it decodes, so copy is also safe) | PTTL 3597702–3599693 (1 h); H1 `ok 5` |
| `usage:v1:` | copy | — | decodes; the Q2 opening balance reads it | H1 `ok 8` and totals |

The PTTL values come from the kept fixture, read at the dump:

```sh
jq -r 'select(.key|test("^(extraction:|response:|ratelimit:|provider-|catalog:runtime:lease)")) | [.key, .pttl_ms] | @tsv' kv.jsonl
```

The current release keeps budget histories in separate `budget:v1:`
records (`internal/limits/reservation/backup_validation.go:14`), and v1.2.1
writes none. So the account and key records copy unchanged, and SU4b adds
the histories for 3 account budgets, 1 key budget, and 1 team budget (SQL
`teams`; L6 identity `unknown_budget_histories` 1). The 4 flat objects need
re-addressing; SU6 owns them.

## Budgets, limits, and usage in the current window (Q2)

All usage falls in one day, so the day, week, and month windows hold the
same totals. Window starts: day 2026-12-03T00:00:00Z, week
2026-11-30T00:00:00Z, month 2026-12-01T00:00:00Z. Spend is in nano-USD.

| Holder | Limit | Window usage |
|---|---|---|
| Account `acct-alpha` | spend 5000000000/month | spend 36012000 (8 requests) |
| | tokens 1000000/day | tokens 90 |
| | stored_bytes 10485760 | counter 1244 |
| | outstanding_jobs 3 | counter 1 |
| Account `acct-beta` | spend 1000000000/week | spend 3000 (1 request), tokens 18 |
| Account `default` | none | none |
| Template `tmpl-standard` (SQL) | spend 2000000000/month | not metered |
| Key `alpha-key` (`acct-alpha`) | spend 1000000000/day | spend 36009000 (6 requests), tokens 72 |
| Key `final-key` (`acct-alpha`) | none | spend 3000 (2 requests), tokens 18 |
| Key `beta-key` (`acct-beta`) | none | spend 3000 (1 request), tokens 18 |
| Key `local-admin` (`default`) | none | none |
| Team `Team Alpha`, grant to `acct-alpha` | budget 2000000000/month | no team counter (no key has a `team_id`) |
| All | — | spend 36015000, 9 requests, tokens 108 |

The 6 `alpha-key` records are the first chat (3000), its cache hit (0),
the refused document chat (0), the two batch lines (3000 each), and the
finished video (36000000). Tokens 72 are 4 × 18: the cache hit counts its
tokens. The pending video is not charged yet.

v1.2.1 counters are `usage:v1:agg:<scope>:<id>:<interval>:<start>:<dimension>`
with scopes `account`, `key`, and `all`, and a team scope that this fixture
does not reach. The 9 usage records (`usage:v1:record:`) carry the
per-request cost.

## Output for the lead

Convert prefixes, by wave-2 task:

- **SU4a** (stored bytes): `limits:v1:stored_bytes:`.
- **SU4b** (budgets): no prefix converts. SU4b adds `budget:v1:`
  histories for the limits in `account:v1:account:` (3), `identity:v1:key:`
  (1), and SQL `teams` (1). The opening balance reads `usage:v1:agg:` (Q2).
- **SU4c** (jobs and job slots): `jobs:v1:account:`,
  `batches:v1:account:`, `limits:v1:outstanding_jobs:`.
- **SU4d** (records): `files:v1:account:` only. Credentials, identity
  records, and presets copy.
- **SU4e** (catalog): no record converter. Both catalog prefixes copy. The
  open item is the fleet head, which v1.2.1 never writes.
- **SU6** (file layout): the 4 flat objects in the object store. The
  filesystem store needs nothing (H5).

No-action candidates:

- SU4d for credentials, identity, and presets. It cannot close as a whole,
  because files convert.
- SU4e for record conversion. It closes as no-action only if the fleet head
  goes to SU8 (Q1).
- None of SU4a, SU4b, SU4c, or SU6 can close.

Plan findings:

1. Migration 0011 backfills `team_budget_origins` once. A team that v1.2.1
   creates after a rollback has no origin, and capture refuses it (H3 side
   finding). The rollback text must rerun the backfill.
2. The proof step must require `missing_grant_accounts` = 0 and
   `unknown_budget_histories` = 0. Capture reports them as counts, not as
   refusals (H6).
3. v1.2.1 object names are flat 32-hex keys, not SHA-256 addresses. They are
   valid `blob.ValidateKey` keys. SU6 must re-address every such object,
   not refuse it; the plan's "Foreign objects" rule would refuse all of
   them. `blob.BackupLegacyObjects` and `legacyBlobAddress`
   (`internal/blob/snapshot.go:53`, `:276`) already map them, and no
   production code calls them.
4. v1.2.1 always uses Valkey database 0.
5. v1.2.1 has no user-create route, so a fixture user needs the identity
   provider or a repository probe.
6. A current gateway start that refuses still applies migrations 0008–0015
   and adopts the audit chain.
7. Fixture determinism needs the canonical projection above.
8. The fixture digest depends on the stub port.
9. The extraction cache is written even when routing refuses.
10. The expiring prefixes lapse about 60 s after the stop.
11. The file-source catalog is accepted asynchronously after start.
12. Each charged chat records `attempts` 2, but only one request reaches
    the provider.
13. v1.2.1 writes no fleet head.
14. The catalog lease record is persistent.
15. Files, jobs, and batches need schema converters. Their changes are
    additions only.
16. The current release refuses Valkey with filesystem bytes or with SQLite
    (H5). The plan must name the source recipe it supports.

## Probe source

None of these probes is committed. Each was built with
`GOTOOLCHAIN=go1.27.4 GOWORK=off go build`.

### `su1probe` (current tree, `.su1probe/main.go`)

```go
// Command su1probe is an untracked SU1 probe. It calls current-code writers
// directly so a test can build states that no CLI exposes on its own.
//
//	su1probe migrate <postgres-url>      apply sqlstore.Migrate only
//	su1probe receipt <prefix>            let the current blob store write its
//	                                      layout receipt on an empty prefix
//	su1probe seed-ns <valkey-url>        write namespaced records (deployment "local")
//	su1probe read-ns <valkey-url> [response-key...]
//	                                      read namespaced copies of the v1.2.1
//	                                      records through the current repositories
package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/agentstation/starport/internal/account"
	"github.com/agentstation/starport/internal/apikey"
	"github.com/agentstation/starport/internal/authmode"
	"github.com/agentstation/starport/internal/blob"
	"github.com/agentstation/starport/internal/credentials"
	"github.com/agentstation/starport/internal/files"
	"github.com/agentstation/starport/internal/jobs"
	"github.com/agentstation/starport/internal/presets"
	"github.com/agentstation/starport/internal/response/cache"
	"github.com/agentstation/starport/internal/sqlstore"
	"github.com/agentstation/starport/internal/storage"
	"github.com/agentstation/starport/internal/usage"
)

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "su1probe:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) > 2 && args[0] == "read-ns" {
		return readNamespaced(ctx, args[1], args[2:])
	}
	if len(args) != 2 {
		return errors.New("usage: su1probe migrate <postgres-url> | receipt <prefix>")
	}
	switch args[0] {
	case "migrate":
		db, err := sqlstore.Open(sqlstore.Config{Type: sqlstore.TypePostgres, Postgres: sqlstore.PostgresConfig{URL: args[1]}})
		if err != nil {
			return err
		}
		return errors.Join(db.Migrate(ctx), db.Close())
	case "receipt":
		store, err := blob.NewObjectStore(ctx, blob.ObjectStoreOptions{
			Bucket: cmp.Or(os.Getenv("SU1_BUCKET"), "su1"), Region: "us-east-1", Endpoint: "http://127.0.0.1:59001", Prefix: args[1],
			AccessKeyID: "starport-test", SecretAccessKey: "starport-local-test-only",
		})
		if err != nil {
			return err
		}
		if _, err := store.Stat(ctx, "su1-receipt-probe"); !errors.Is(err, blob.ErrNotFound) {
			return fmt.Errorf("stat on empty prefix: want not found, got %v", err)
		}
		return nil
	case "read-ns":
		return readNamespaced(ctx, args[1], nil)
	case "seed-ns":
		// Namespaced records for deployment "local" through the current
		// concept repositories: one account with no limits, one preset.
		store, err := storage.Open(storage.Config{Type: storage.StorageTypeValkey, Valkey: storage.ValkeyConfig{DeploymentID: "local", URL: args[1]}})
		if err != nil {
			return err
		}
		accounts, err := account.Open(store)
		if err != nil {
			return errors.Join(err, store.Close())
		}
		if _, err := accounts.Create(ctx, account.Account{ID: "acct-ns", Name: "Namespaced"}); err != nil {
			return errors.Join(err, store.Close())
		}
		saved, err := presets.Open(store)
		if err != nil {
			return errors.Join(err, store.Close())
		}
		now := time.Now().UTC()
		if _, err := saved.Create(ctx, presets.Preset{Name: "ns-preset", Config: presets.Config{Model: "openai/gpt-4o-mini"}, CreatedAt: now, UpdatedAt: now}); err != nil {
			return errors.Join(err, store.Close())
		}
		return store.Close()
	}
	return fmt.Errorf("unknown probe %q", args[0])
}

type responseStore struct{ storage.KVStore }

func (s responseStore) GetResponse(ctx context.Context, key string) ([]byte, bool, error) {
	data, err := s.Get(ctx, "response:"+key)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, false, nil
	}
	return data, err == nil, err
}

func (responseStore) SetResponse(context.Context, string, []byte) error {
	return errors.New("read only")
}

// readNamespaced runs one strict read per v1.2.1 prefix and prints one line
// for each: the prefix, ok or FAIL, and the count or the error.
func readNamespaced(ctx context.Context, url string, responseKeys []string) error {
	store, err := storage.Open(storage.Config{Type: storage.StorageTypeValkey, Valkey: storage.ValkeyConfig{DeploymentID: "local", URL: url}})
	if err != nil {
		return err
	}
	defer store.Close()
	failed := 0
	report := func(prefix string, count int, err error) {
		if err != nil {
			failed++
			fmt.Printf("%s\tFAIL\t%v\n", prefix, err)
			return
		}
		fmt.Printf("%s\tok\t%d\n", prefix, count)
	}
	const alpha = "acct-alpha"
	if repo, err := account.Open(store); err != nil {
		report("account:v1:", 0, err)
	} else {
		records, err := repo.List(ctx, 100, 0)
		report("account:v1:", len(records), err)
	}
	if repo, err := apikey.Open(store); err != nil {
		report("identity:v1:", 0, err)
	} else {
		records, err := repo.List(ctx, 100, 0)
		for _, record := range records {
			if err == nil {
				_, err = repo.GetByID(ctx, record.APIKey.ID)
			}
		}
		report("identity:v1:", len(records), err)
	}
	if repo, err := credentials.Open(store); err != nil {
		report("credentials:v1:", 0, err)
	} else {
		records, err := repo.ListAll(ctx, 100)
		report("credentials:v1:", len(records), err)
	}
	if repo, err := presets.Open(store); err != nil {
		report("presets:v1:", 0, err)
	} else {
		records, err := repo.List(ctx, 100)
		if err == nil {
			_, err = repo.Get(ctx, "su1-preset")
		}
		report("presets:v1:", len(records), err)
	}
	if repo, err := authmode.Open(store); err != nil {
		report("authmode:v1:", 0, err)
	} else {
		_, err := repo.Get(ctx)
		report("authmode:v1:", 1, err)
	}
	if repo, err := files.OpenRepository(store); err != nil {
		report("files:v1:account:", 0, err)
	} else {
		records, err := repo.List(ctx, alpha, 100)
		report("files:v1:account:", len(records), err)
	}
	if repo, err := jobs.OpenRepository(store); err != nil {
		report("jobs:v1:account:", 0, err)
	} else {
		records, err := repo.List(ctx, alpha, 100)
		report("jobs:v1:account:", len(records), err)
	}
	if repo, err := jobs.OpenBatchRepository(store); err != nil {
		report("batches:v1:account:", 0, err)
	} else {
		records, err := repo.List(ctx, alpha, 100)
		report("batches:v1:account:", len(records), err)
	}
	if repo, err := usage.Open(store, usage.Options{}); err != nil {
		report("usage:v1:", 0, err)
	} else {
		page, err := repo.List(ctx, usage.Query{AccountID: alpha})
		count := len(page.Records)
		for _, scope := range []usage.Scope{usage.AccountScope(alpha), usage.AccountScope("acct-beta")} {
			for _, interval := range []string{usage.IntervalDay, usage.IntervalWeek, usage.IntervalMonth} {
				if err == nil {
					_, err = repo.Totals(ctx, scope, interval, time.Now().UTC())
				}
			}
		}
		report("usage:v1:", count, err)
	}
	if repo, err := cache.Open(responseStore{store}, nil); err != nil {
		report("response:", 0, err)
	} else {
		count := 0
		for _, key := range responseKeys {
			_, _, found, err := repo.GetChat(ctx, key)
			if err != nil {
				report("response:", count, fmt.Errorf("%s: %w", key, err))
				count = -1
				break
			}
			if found {
				count++
			}
		}
		if count >= 0 {
			report("response:", count, nil)
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d prefixes failed", failed)
	}
	return nil
}
```

### `su1probe-v121` (v1.2.1 tree, `.su1probe/main.go`)

```go
// Command su1probe drives v1.2.1's own identity repository on a given
// PostgreSQL database. Untracked SU1 probe; it runs inside the v1.2.1 tree.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/agentstation/starport/internal/identity"
	"github.com/agentstation/starport/internal/sqlstore"
)

func main() {
	if err := run(context.Background(), os.Args[1], os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, "su1probe-v121:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, url, teamID string) error {
	db, err := sqlstore.Open(sqlstore.Config{Type: "postgres", Postgres: sqlstore.PostgresConfig{URL: url}})
	if err != nil {
		return err
	}
	defer db.Close()
	repos, err := identity.Open(db)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	step := func(name string, err error) error {
		fmt.Printf("%-28s %v\n", name, errOK(err))
		return err
	}
	temp, err := repos.Users.Create(ctx, identity.User{ID: "su1-user-temp", Subject: "github:su1-temp", Email: "temp@su1.invalid", CreatedAt: now, UpdatedAt: now})
	if step("user create (temp)", err) != nil {
		return err
	}
	_, err = repos.Memberships.Add(ctx, identity.Membership{UserID: temp.User.ID, TeamID: teamID, CreatedAt: now})
	if step("membership add (temp)", err) != nil {
		return err
	}
	if step("membership remove (temp)", repos.Memberships.Remove(ctx, temp.User.ID, teamID)) != nil {
		return errors.New("stop")
	}
	if step("user delete (temp)", repos.Users.Delete(ctx, temp.User.ID, temp.Revision)) != nil {
		return errors.New("stop")
	}
	kept, err := repos.Users.Create(ctx, identity.User{ID: "su1-user-kept", Subject: "github:su1-kept", Email: "kept@su1.invalid", CreatedAt: now, UpdatedAt: now})
	if step("user create (kept)", err) != nil {
		return err
	}
	_, err = repos.Memberships.Add(ctx, identity.Membership{UserID: kept.User.ID, TeamID: teamID, CreatedAt: now})
	return step("membership add (kept)", err)
}

func errOK(err error) string {
	if err == nil {
		return "ok"
	}
	return err.Error()
}
```

### `su1fs-v121` (v1.2.1 tree) and `su1fsget` (current tree)

```go
// Command su1fs writes one object through the v1.2.1 filesystem store.
package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/agentstation/starport/internal/blob"
)

func main() {
	store, err := blob.NewFilesystem(os.Args[1])
	if err == nil {
		_, err = store.Put(context.Background(), os.Args[2], strings.NewReader("v1.2.1 file bytes\n"))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "su1fs:", err)
		os.Exit(1)
	}
}
```

```go
// Command su1fsget reads one object through the current filesystem store.
package main

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/agentstation/starport/internal/blob"
)

func main() {
	store, err := blob.NewFilesystem(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, "su1fsget:", err)
		os.Exit(1)
	}
	body, err := store.Get(context.Background(), os.Args[2])
	if err != nil {
		fmt.Fprintln(os.Stderr, "su1fsget:", err)
		os.Exit(1)
	}
	defer body.Close()
	data, err := io.ReadAll(body)
	if err != nil {
		fmt.Fprintln(os.Stderr, "su1fsget:", err)
		os.Exit(1)
	}
	fmt.Printf("%q\n", data)
}
```
