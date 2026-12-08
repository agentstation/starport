---
title: Deployment recipes
area: architecture
order: 4
summary: Read the durable owners, memory state, budget admission, checks, and recovery of each target T1 to T7, and the latency profile that applies to it.
---

A deployment recipe tells an operator how one architecture target keeps, serves, admits, and recovers its state. This topic gives one recipe for each target in the [target table](targets.md#target-table). Each recipe gives these parts:

- **Durable owners:** the store that keeps each kind of record across a restart.
- **Memory state:** the state that the process builds in memory and serves from.
- **Budget admission:** how the gateway reserves spend capacity before it sends a request to a provider.
- **Checks:** commands that show the recipe works.
- **Recovery:** what to do after a failure.

The status line of each recipe is the same as the status in the target table. A "Supported" status means that a tested result covers the durability, the recovery, and the replica behavior of the target.

The checks on this page use these variables. Set the ones that your target needs:

- `STARPORT_URL`: the base URL of the gateway, such as `http://127.0.0.1:7827`.
- `STARPORT_ADMIN_KEY`: a gateway API key with the admin role. Refer to [Use an admin gateway API key](../start/keys-and-roles.md#use-an-admin-gateway-api-key).
- `STARMAP_URL`: the HTTPS URL of a Starmap server, for T1 and T5.
- `STARPORT_CATALOG_SOURCE_API_KEY`: the credential that the gateway sends to the Starmap server, for T5.

## Latency profiles

Two latency profiles state engineering targets for the time that Starport adds to a request. The values are not yet measured. No run in this release satisfies or qualifies them. Each value is in milliseconds.

| Measure | `local` profile | `fleet` profile |
| --- | --- | --- |
| Stores | Badger, SQLite, and file system | Valkey, PostgreSQL, and object storage |
| Replicas | 1 | 3 |
| Maximum store round trip p99 | Not applicable | 0.5 |
| Paired added latency p50 | 0.5 | 1.5 |
| Paired added latency p95 | 1 | 2.5 |
| Paired added latency p99 | 2 | 4 |
| Paired added latency p99.9 | 5 | 8 |
| First-byte added latency p99 | 2 | 4 |
| First-token added latency p99 | 2 | 4 |
| Per-event forwarding p99 | 0.25 | 0.25 |

| Target | Profile |
| --- | --- |
| T1 | None. T1 sends no inference request. |
| T2 and T3 | `local` |
| T4 | `fleet` |
| T5 and T6 | `local` for one gateway process, `fleet` for a fleet |
| T7 | None. The profiles do not cover development mode. |

The targets apply to warm state: valid policy and credentials, pooled connections, and a disabled or missed response cache. A latency target never permits a gateway to skip required budget admission.

Each chat response has the `x-starport-overhead-ms` header. It measures part of the request processing only. Authentication, rate limits, and budget checks come before its timer, so it is not the complete added latency.

## T1 standalone Starmap

**Status:** Starmap product. Outside this release.

One Starmap writer owns the generation files in a filesystem store on one host. T1 has no Starport store, and it sends no inference request, so it has no budget admission. The Starmap guides own this recipe. Start with [Run a central Starmap server](../operate-starmap/central-server.md).

**Checks:**

```bash
curl -fsS "$STARMAP_URL/api/v1/ready"
```

**Recovery:** Refer to [Starmap state recovery and unrecognized journals](../operate-starmap/journals-and-recovery.md). A Starport gateway that reads the server keeps its accepted catalog while the server stops.

## T2 persistent local Starport

**Status:** Supported

One gateway process keeps its state on the local host. `starport dev` and `starport serve` run this recipe from the platform storage root. `<data>` in the table is the data directory that `starport config paths` prints. Refer to [Run a persistent local gateway](../start/local-persistent.md).

**Durable owners:**

| Role | Durable owner |
| --- | --- |
| KV records and budget reservations | Badger at `<data>/badger` |
| Relational records | SQLite at `<data>/sqlite/starport.db` |
| File bytes | The local directory `<data>/files` |
| Accepted catalog | The catalog state directory of the instance and the baseline at `<data>/catalog/baseline` |
| Configuration | The local configuration file and the process environment |
| Master key | The secret source of the operator. No store holds it. |

**Memory state:** The process serves each request from this memory state:

- Immutable catalog indexes. Starport builds them before activation. One process holds at most four runtime generations.
- The applied configuration revision.
- Cached authorization. One entry lasts at most 60 seconds from verification. The cache holds at most 1,024 bundles and 16 MiB of encoded policy.
- Managed credential material. The defaults are 1,024 entries and 16 MiB of secret bytes.
- The local response cache: 1 hour and 256 MB.
- Model metadata: 6 hours and 16 MB.

The readiness probe reads memory only. Memory holds no durable record. A restart builds this state again from the durable owners, or starts with an empty cache.

**Budget admission:**

- `STARPORT_BUDGET_ADMISSION_MODE=atomic` is the default and the only supported mode.
- Each provider attempt reserves capacity in the KV store before dispatch.
- An uncertain provider charge keeps its reservation.
  When a stream ends without provider usage and no job owns the attempt, budget recovery settles the charge at the full reservation after the last budget window of the attempt ends.
  When a gateway stops after dispatch and before settlement, and no job owns the attempt, budget recovery settles the charge at the full reservation 24 hours after the last budget window ends.
- A strict budget refuses unknown capacity.
- Budget windows use the time of the admission authority.
- Local quota leases, cached-balance admission, and disabled admission fail configuration validation.

In T2, Badger holds the reservation ledger.

**Checks:** Run these commands while the gateway runs:

```bash
starport config paths --files &&
  starport doctor --json | jq -e '.ok' &&
  curl -fsS -o /dev/null "$STARPORT_URL/health/live" &&
  curl -fsS -o /dev/null "$STARPORT_URL/health/ready" &&
  echo "PASS: the gateway is live and ready"
```

The `doctor` command prints `true`, and the last line starts with `PASS`. A failed check stops the chain and prints no `PASS` line. Without `--probe`, it skips the storage check. The running gateway holds an exclusive lock on Badger, so `starport doctor --probe` cannot open the store at that time. To check the stores, stop the gateway, and then run `starport doctor --probe --json`.

**Recovery:** Stop the gateway, close the recovery approval, and capture the stores with `starport backup create`. Verify the set with `starport backup verify`. Keep the master key apart from the backup set. Refer to [Back up a stopped deployment](../storage/backup-and-restore.md#back-up-a-stopped-deployment) and [Recovery terms](../storage/backup-and-restore.md#recovery-terms). A file copy of the stopped data directory is also permitted.

## T3 one production server

**Status:** Available. Single-process recovery tested. Production qualification open.

T3 uses the T2 storage recipe on durable volumes with explicit service paths. One active gateway process runs. The default Compose file is the reference container recipe for T3.

**Durable owners:** The durable owners are the same as in [T2](#t2-persistent-local-starport). The Compose recipe puts them on three named volumes:

| Volume | Container path | Durable owner |
| --- | --- | --- |
| `starport-config` | `/var/lib/starport/config` | The configuration file |
| `starport-data` | `/var/lib/starport/data` | Badger, SQLite, file bytes, and the catalog baseline |
| `starport-state` | `/var/lib/starport/state` | The catalog runtime and the credential state |

The image creates these directories with mode `0700`, and a new volume keeps that mode. Recovery activation refuses a data directory that grants group or other access.

The container has a read-only root file system. `/tmp` and the rebuildable cache at `/var/lib/starport/cache` use tmpfs. A deployment that writes outside the declared mounts stops at start.

**Memory state:** The memory state is the same as in [T2](#t2-persistent-local-starport). A container replacement clears it. The new container builds it again from the volumes.

**Budget admission:** The admission is the same as in [T2](#t2-persistent-local-starport). Badger on the `starport-data` volume holds the reservation ledger.

**Checks:** The image has the Starport binary and no shell tools, such as `curl`. Run the Starport commands in the container, and run the health probes from the host on the published port:

```bash
docker compose exec starport starport config paths --files &&
  docker compose exec starport starport doctor --json &&
  curl -fsS -o /dev/null http://127.0.0.1:7827/health/live &&
  curl -fsS -o /dev/null http://127.0.0.1:7827/health/ready &&
  echo "PASS: the gateway is live and ready"
```

The last line starts with `PASS`. The `doctor` command exits with a nonzero status when a check fails, so the chain stops before the `PASS` line.

If you set `STARPORT_PORT`, use that port on the host. Container tests of this recipe replace the container and read the records again, restore a cold backup into fresh volumes, and prove the read-only root and the declared writable mounts.

**Recovery:** The T2 backup procedure applies. The recovery tests prove a backup, a restore, and an activation from one local process to a fresh local process. These limits apply:

- A move to the shared recipe follows [Local data to the shared recipe](../storage/migration.md#local-data-to-the-shared-recipe).
- `starport backup write-history` writes only a package for a controlled stop. No shipped command writes steps for activity after the backup.
- The open qualification work covers catalog authority, recovery after a real fault, and the complete request latency.

## T4 replicated Starport

**Status:** Fleet qualified on Valkey 7.2.14 and PostgreSQL 16.15. Failover limits apply.

Several replicas share one Valkey primary, one PostgreSQL database, and one object store. One replica at a time holds the refresh lease and owns provider acquisition, which is the collection of provider observations for a new catalog generation. The other replicas follow the shared accepted head, which is the newest generation that passed the checks of Starport. Refer to [Initialize and run a fleet](../operate-starport/fleet.md).

Each fleet runs in one region with one PostgreSQL primary, one Valkey authority, and one object-store bucket. Cross-region replication and multi-region failover are out of scope.

**Durable owners:**

| Role | Durable owner |
| --- | --- |
| KV records, budget reservations, and catalog generations | One standalone Valkey 7.2.14 primary |
| Relational records and the shared configuration revision | PostgreSQL 16.15 |
| File bytes | One S3-compatible object store bucket |
| Refresh lease and accepted head | Valkey |
| Local admin token and catalog runtime | A private state directory for each replica |
| Master key | The secret source of the operator. Each replica uses the same key. |

Valkey Cluster, MySQL, and Redis are not qualified. The fleet refuses MySQL and Valkey Cluster.

**Memory state:** Each replica keeps the memory state of [T2](#t2-persistent-local-starport) for itself. No replica shares memory with another replica. A follower checks the shared accepted head every 30 seconds and activates a new head in memory. The local response cache stays private to each replica. A separate cache service can share response bytes. Refer to [Optional caches](../storage/caches.md).

**Budget admission:** The admission is the same as in [T2](#t2-persistent-local-starport). Valkey holds the reservation ledger for every replica. Each reservation uses a compare-and-swap write. Two replicas therefore cannot spend the same capacity.

**Checks:** Run these commands on one replica:

```bash
rm -f status.json
starport doctor --probe --json | jq -e '.ok' &&
  curl --fail-with-body -sS -o status.json -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
    "$STARPORT_URL/api/v1/admin/catalog/status" &&
  jq '{usable: .runtime.usable, accepted: .route_validation.accepted.generation_id}' status.json &&
  jq -e '.runtime.usable == true and (.route_validation.accepted.generation_id // "") != ""' status.json
```

The first command prints `true`. The status shows `"usable": true` and the generation ID of the accepted head, and the last line is `true`. Do not use `runtime.fallback` for this check. With a source other than `embedded`, it stays `true` until the replica keeps a generation from its upstream source.

A container test of this recipe runs two replicas against fresh stores. It replaces both gateway containers and reads the keys, the credentials, and the files again. It starts each replica on the `embedded` and `file` sources without a GitHub route. It also restores a backup into fresh targets, writes the history package, and activates the restored target.

**Recovery:** Fence every writer and close the recovery approval before a backup. Refer to [Recovery terms](../storage/backup-and-restore.md#recovery-terms). `starport backup adopt` opens a closed populated deployment again with its live stores in place. It supports a Valkey restart and a Valkey promotion. Refer to [Adopt a populated deployment in place](../storage/backup-and-restore.md#adopt-a-populated-deployment-in-place).

These limits apply:

- The first replica attachment to a Valkey primary without a replication backlog changes its replication ID, `master_replid`. A restart or a promotion also changes it. The gateways then refuse admission until an operator adopts the deployment again.
- The recovery point objective is zero acknowledged writes after a persistent Valkey restart. It is also zero after an import of a fenced capture into empty targets.
- A replica promotion can lose each write that only the old primary acknowledged. The product does not bound this loss.
- `starport backup write-history` writes only a package for a controlled stop. No shipped command writes steps for activity after the backup.

## T5 internal Starmap server

**Status:** Source kind available. Server is Starmap.

One internal Starmap server defines catalog membership for one or more Starport deployments. Each gateway uses `STARPORT_CATALOG_SOURCE=starmap`.

**Durable owners:** The Starmap server owns its generations as in [T1](#t1-standalone-starmap). Each gateway owns its records with the T2, T3, or T4 recipe. Each gateway keeps its own accepted catalog in its own catalog state.

**Memory state:** Each gateway keeps the memory state of its own recipe. A gateway serves from its accepted catalog. It does not call the Starmap server during an inference request.

**Budget admission:** The admission of the gateway recipe applies. The source API key is a catalog credential. It never pays a provider.

**Checks:**

```bash
rm -f manifest.json status.json
curl -fsS -o /dev/null "$STARMAP_URL/api/v1/ready" &&
  ANONYMOUS=$(curl -sS -o /dev/null -w '%{http_code}' "$STARMAP_URL/api/v1/catalog/manifest") &&
  { [ "$ANONYMOUS" = 401 ] || { echo "FAIL: the manifest route answered $ANONYMOUS without a credential"; false; }; } &&
  curl -fsS -o manifest.json -H "Authorization: Bearer $STARPORT_CATALOG_SOURCE_API_KEY" \
    "$STARMAP_URL/api/v1/catalog/manifest" &&
  jq -er '.generation_id | select(length > 0)' manifest.json &&
  curl --fail-with-body -sS -o status.json -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
    "$STARPORT_URL/api/v1/admin/catalog/status" &&
  jq -e '.runtime.source_kind == "starmap" and .route_validation.state == "accepted" and (.route_validation.accepted.generation_id // "") != ""' status.json
```

The block prints the server generation ID and `true`. The readiness route is public. The manifest route must refuse a request without a credential with `401`, so a manifest read with the source API key proves the credential. If the server runs without authentication, the block prints a `FAIL` line. The last line proves that the gateway reads the `starmap` source and routes on an accepted head. A changed accepted generation ID does not prove that the gateway accepted a new publication. To prove it, refer to step 8 of [Connect replicas to a central server](../operate-starmap/central-server.md#connect-replicas-to-a-central-server).

**Recovery:** A gateway keeps its accepted catalog and continues to route when the server stops. With the `require_authority` startup policy, the gateway keeps the catalog but refuses new requests after the authority permission expires. Refer to [Authority](../catalog-lifecycle/observations-and-authority.md#authority). Recover each gateway with the procedure of its recipe. Recover the server with [Starmap state recovery and unrecognized journals](../operate-starmap/journals-and-recovery.md).

## T6 restricted or air-gapped installation

**Status:** File source available

No host inside the boundary reaches GitHub. An operator moves a verified catalog file across the boundary. Refer to [Imports and the air-gapped mirror](../operate-starmap/imports-and-mirrors.md).

**Durable owners:** The process count selects the gateway recipe: T2 or T3 for one process, T4 for a fleet. The operator owns the transferred catalog file and its verification bundle. Each gateway keeps its own accepted catalog.

**Memory state:** Each gateway keeps the memory state of its own recipe. A late transfer changes the freshness grade only. The accepted head keeps every route.

**Budget admission:** The admission of the gateway recipe applies.

**Checks:**

```bash
rm -f status.json
curl --fail-with-body -sS -o status.json -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
  "$STARPORT_URL/api/v1/admin/catalog/status" &&
  jq '{source: .runtime.source_kind, freshness: .freshness.catalog}' status.json &&
  jq -e '.runtime.source_kind == "file" and .route_validation.state == "accepted"' status.json
```

The command prints `"file"`, a freshness grade, and `true`. To prove that the gateway accepted a transferred file, refer to [Imports and the air-gapped mirror](../operate-starmap/imports-and-mirrors.md). The container test of the T4 recipe also starts replicas on the `file` source without a GitHub route.

**Recovery:** A file that fails verification leaves the accepted head in place. Move a verified file again, and then recover each gateway with the procedure of its recipe.

## T7 ephemeral development

**Status:** Supported

`starport dev --ephemeral` keeps the KV and relational records in in-memory Badger and SQLite. File bytes and catalog state stay in a scratch directory. Refer to [Run a scratch development gateway](../start/temporary-development.md).

**Durable owners:** No role is durable. The gateway loses all data at shutdown.

**Memory state:** The memory state is the same as in [T2](#t2-persistent-local-starport). The records also stay in memory.

**Budget admission:** The admission is the same as in [T2](#t2-persistent-local-starport). The in-memory Badger store holds the reservation ledger. A shutdown removes the ledger.

**Checks:** In the first terminal, start the gateway. It runs in the foreground:

```bash
starport dev --ephemeral
```

The command prints a `URL:` line. It uses port 7827, or a fallback port when port 7827 is busy. In a second terminal, set `STARPORT_URL` to that URL, and then run:

```bash
curl --fail "$STARPORT_URL/health/ready"
```

A persistent storage setting stops the start before storage access.

**Recovery:** T7 has no backup. A new start has empty stores. Refer to [Scratch directory recovery](../start/temporary-development.md#scratch-directory-recovery) for scratch files that remain after a crash.
