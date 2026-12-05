---
title: Move between storage modes
area: storage
order: 3
summary: Learn which storage moves this release supports, move catalog runtime state with a phased command, and avoid a setting change that strands data.
---

A storage setting selects a store. It does not copy data into that store. Use only the moves that this topic names, and make a verified backup before each move.

## What a setting change does

| Change | Result |
| --- | --- |
| `STARPORT_STORAGE_MODE` from `badger` to `valkey` | The gateway opens an empty Valkey store. The Badger data stays on disk. |
| `STARPORT_STORAGE_SQL_MODE` or a SQL path | The gateway opens a different relational store. |
| `STARPORT_FILES_BACKEND` or `STARPORT_FILES_PATH` | The gateway reads file bytes from a different location. |
| `STARPORT_DEPLOYMENT_ID` | The gateway selects different records in the same services. It does not rename or copy records. |
| A root or path setting | The gateway uses the new path. It does not copy files. |

Each row strands the previous data. The new store does not contain the old keys, credentials, or records.

## Moves in this release

| Move | Support |
| --- | --- |
| Catalog runtime directory to a new path | `starport migrate runtime` |
| Data of an earlier release at its old default path | Before an upgrade, run `starport config paths --legacy --json`. Keep the old path with explicit path settings. Refer to [Locations of earlier releases](../configure/paths.md#locations-of-earlier-releases). |
| Configuration authority between local and shared | `starport config migrate`. It writes a configuration revision with an audit record, and it moves no storage data. Refer to [Configuration sources and precedence](../configure/precedence.md#shared-management). |
| A new, empty shared deployment | `starport fleet init`. It moves no existing data. Refer to [Initialize and run a fleet](../operate-starport/fleet.md). |
| A backup set to stores of the same recipe | Coordinated recovery |
| Local recipe data to the shared recipe | Coordinated recovery into empty shared stores. Refer to [Local data to the shared recipe](#local-data-to-the-shared-recipe). |
| A shared deployment of v1.3.0 or later to this release | Stop every replica, and upgrade every replica together. Refer to [Shared deployments of earlier releases](#shared-deployments-of-earlier-releases). |
| A shared deployment of v1.2.1 to this release | `starport upgrade` converts the records in the same stores. Refer to [Upgrade a shared deployment of v1.2.1](#upgrade-a-shared-deployment-of-v121). |
| A shared deployment of v1.2.0 to this release | Not proved. Refer to [Supported sources](#supported-sources). |
| A shared deployment of v1.1.0 or earlier to this release | Not supported. Refer to [Shared deployments of earlier releases](#shared-deployments-of-earlier-releases). |

## Move the catalog runtime directory

**Audience:** an operator who must put the catalog runtime of one instance on a different volume or path.

**Before you start:**

- Stop the gateway of this instance.
- Get the scheduler identity of the original runtime. Run `starport config paths` with the configuration of the original runtime. The `Scheduler identity status` line, or `scheduler_identity.status` in the `--json` report, tells you which value to use:
  - `retained`: use the `Scheduler identity` value. Its origin is `configured` when `STARPORT_SCHEDULER_IDENTITY` sets it, or `instance_seed` when the runtime derives it from a private seed in its directory. `prepare` verifies this value and refuses each other value.
  - `absent`: the runtime has not selected an identity yet. If the runtime directory has no `owner.json` file, `prepare` cannot verify an identity. Use the `STARPORT_SCHEDULER_IDENTITY` value of the configuration, or select a new, stable value when the configuration does not set it. The `--json` result then shows `identity_verified` as `false`. If the directory has an `owner.json` file but no instance seed, start and stop the gateway one time to create the seed, and run `starport config paths` again.
  - `conflict`: the ownership record binds a different deployment, instance, or identity override, or the runtime state is not valid. Do not move the runtime. Correct the configuration so that it selects the original owner, and run the command again.
  - `unavailable` or `unverified`: Starport cannot read the ownership record on this platform or with these permissions. The `Scheduler identity error` line gives the cause when one is known. Keep that runtime at its current path.
- Create a private journal directory.
- Keep the same catalog KV backend, deployment ID, instance ID, and scheduler identity during the move.
- Set `STARPORT_URL` to the URL of this gateway, such as `http://127.0.0.1:7827`.

**Steps:**

1. Set the values of this move:

   ```bash
   export OPERATION="runtime-move-2026-12-01"
   export SOURCE="/var/lib/starport/state/catalog/runtime/gateway-1"
   export TARGET="/mnt/catalog-volume/starport/runtime/gateway-1"
   export JOURNAL="/var/lib/starport/migration-journal"
   export IDENTITY="retained-scheduler-identity"
   ```

2. Record the source inventory and bind the journal to the catalog KV store:

   ```bash
   starport migrate runtime prepare \
     --operation "$OPERATION" \
     --source "$SOURCE" \
     --target "$TARGET" \
     --journal "$JOURNAL" \
     --identity "$IDENTITY" \
     --json
   ```

3. Run `starport migrate runtime stage` with the same five flags. It copies and verifies private staging files.
4. Run `starport migrate runtime publish` with the same five flags. It installs the target and retires the source runtime.
5. In the primary configuration file, set `STARPORT_CATALOG_STATE_DIR` to the target path and `STARPORT_SCHEDULER_IDENTITY` to the retained identity.
6. In the same file, save the unchanged KV selection: `STARPORT_STORAGE_MODE` and the absolute `STARPORT_STORAGE_BADGER_PATH` or `STARPORT_STORAGE_VALKEY_URL`. Keep credentials in their secret source.
7. Run `starport migrate runtime complete` with the same five flags.
8. Start the gateway, and check the result:

   ```bash
   starport config paths
   curl -fsS "$STARPORT_URL/health/ready"
   ```

**Expected result:** Each phase exits with status 0. The `--json` result names `journal_directory` and `host_journal_directory`. `starport config paths` shows the target path as the catalog runtime location. `/health/ready` returns `200`.

**If it fails:** Correct the reported cause. Then run the same phase again with the same five values. Do not delete the journal or the source files before `complete`. A different catalog store cannot resume the operation.

**Related settings:** `STARPORT_CATALOG_STATE_DIR`, `STARPORT_SCHEDULER_IDENTITY`, `STARPORT_INSTANCE_ID`.

This command does not move Badger, SQLite, a SQL service, uploaded files, or the catalog workspace. An environment value alone cannot complete the move, because `complete` reads the configuration file.

## Local data to the shared recipe

**Audience:** an operator who must move one local deployment from Badger, SQLite, and a file directory to Valkey, PostgreSQL, and object storage.

The move is a coordinated recovery into empty shared stores. It copies gateway API keys, accounts, budgets, provider credentials, uploaded files, users, teams, memberships, grants, usage, and audit records. It does not change the local stores. The local stores are the rollback path.

The move needs a full stop. The local deployment cannot serve requests from the start of the capture until the first shared gateway is ready.

A local gateway does not read the recovery approval at startup, so `starport backup close` does not stop it. The writer fence is mandatory. Stop each local writer, and prevent its restart outside Starport. Local writers include the gateway, each background worker, and source acquisition. Keep the local fence after the move. A local gateway that starts again accepts the same keys and spends the same budgets in different stores. Refer to [Recovery terms](backup-and-restore.md#recovery-terms).

**Before you start:**

- Provision Valkey, PostgreSQL, and an object store bucket for the shared recipe. Each store must be empty. The [fleet requirements](../operate-starport/fleet.md#fleet-requirements) apply.
- Do not run `starport fleet init` on these stores. The activation approves them.
- Write the target configuration. Use the same `STARPORT_DEPLOYMENT_ID` and the same master key as the local deployment. The `deployment_id` value of the `backup create` output gives the local deployment ID.
- Set `STARPORT_CONFIG_MANAGEMENT=local` in the target configuration. The Valkey recipe selects shared configuration management by default. The restore writes no shared configuration revision, and a gateway under shared management without a revision refuses to start. To use shared management after the move, refer to [Switch to shared management](#switch-to-shared-management).
- Give each shared gateway a new, empty catalog state directory.

**Steps:**

1. With the local configuration, stop and fence every local writer, close recovery approval, capture the local stores, and verify the set. Refer to [Back up a stopped deployment](backup-and-restore.md#back-up-a-stopped-deployment). Keep `manifest_sha256` and `deployment_id` outside the backup set.
2. With the target configuration, restore the set into the empty shared stores. Run every step of [Restore a backup set](backup-and-restore.md#restore-a-backup-set). The import inspection uses replay sequence `0` for each store and the identity of the new Valkey primary.
3. Start the first shared gateway with the target configuration. Check `/health/ready` before you permit traffic.

**Expected result:** `starport backup activate` reports `completed_phases` 3, `historically_complete` true, `current_admission_valid` true, and `restricted` false. The shared gateway serves the catalog generation of the local deployment.

**Verify parity:**

1. Compare the `references` counts of `backup create`, `backup prepare`, and `backup inspect-import`. Each count must be equal. The counts include keys, accounts, credential records, file records, users, teams, memberships, grants, budget windows, and budget records.
2. The reference report does not count usage or audit records. Compare the usage and audit listings of the shared gateway with the listings of the local gateway before the stop.
3. Send one request with an existing gateway API key. The account and budget of the key must be the same as before the move.
4. Read one uploaded file. Its bytes must be the same as before the move.

**If it fails:**

- `backup prepare` refuses shared stores that hold records. The refusal does not change those records. Use new, empty stores for a new attempt.
- `backup prepare` refuses a target with a different deployment ID or a different master key.
- `backup create` refuses an open approval. Run `starport backup close` again.
- After a failure, keep every fence. The local stores stay the rollback path.

**Related settings:** `STARPORT_DEPLOYMENT_ID`, `STARPORT_SECURITY_MASTER_KEY`, `STARPORT_CONFIG_MANAGEMENT`, `STARPORT_STORAGE_MODE`, `STARPORT_STORAGE_SQL_MODE`, `STARPORT_FILES_BACKEND`, and `STARPORT_CATALOG_STATE_DIR`.

**Join a second replica:** Use the same target configuration with a different `STARPORT_INSTANCE_ID` and a new, empty catalog state directory. Do not run `backup prepare`, `backup activate`, or `fleet init` again. The replica loads the catalog generation that the activation accepted and accepts the same keys. Run `starport auth rotate` on the replica to make its local admin token. Refer to [Add a replica](../operate-starport/fleet.md#add-a-replica).

**Roll back:** You can roll back while the local stores are unchanged.

1. Stop and fence every shared gateway.
2. Remove the local fence, and start the local gateway with the local configuration.
3. Check `/health/ready`.

The local gateway serves the records of the capture. Records that the shared deployment wrote after activation stay in the shared stores. The local deployment does not receive them. Reconcile that usage and spend separately.

**Limits:**

- After the move, the shared catalog head has a recovery origin and no refresh lease. The first gateway that gets the lease publishes the same generation again at the next revision. A baseline promotion after the move completes only while a running gateway holds the refresh lease.
- If you ran `starport migrate runtime prepare` on the local deployment, its receipt moves too. On the shared target, the same operation ID then refuses because the store identity is different. Use a new operation ID.
- This release does not qualify this move for production.

### Switch to shared management

Do these steps after the parity checks pass.

1. With the target configuration, write the first shared revision from the local catalog values:

   ```bash
   starport config migrate --to shared --json
   ```

2. Remove `STARPORT_CONFIG_MANAGEMENT=local` from the target configuration of each shared gateway, or set it to `shared`.
3. Restart each shared gateway, and check `/health/ready`.
4. Read the authority:

   ```bash
   starport config effective --json | jq -e '.management == "shared"' ||
     echo "FAIL: the authority is not shared"
   ```

   The command prints `true`. Refer to [Shared management](../configure/precedence.md#shared-management).

## Shared deployments of earlier releases

Complete this upgrade before you promote a new catalog baseline. Release v1.3.0 and later keep each Valkey record under a deployment namespace, `{starport:v1:<base64url-deployment-id>:}kv:`. A shared deployment of v1.2.0 or v1.2.1 keeps its Valkey records without this prefix. A gateway of this release does not read unprefixed records. `starport upgrade` converts the records of v1.2.1 into the namespace.

**A shared deployment of v1.3.0 or later.** Upgrade every replica together:

1. Stop every replica.
2. Copy each store with its own tools: a dump of the SQL database, a Valkey snapshot, and a copy of the file bytes. The backup commands of this release refuse the schema of an earlier release.
3. Install this release on every replica.
4. Start one replica. At startup, it applies the new relational schema migrations. Check `/health/ready`.
5. Start the other replicas, and check `/health/ready` on each.

Do not run replicas of two releases in one fleet, because the audit chain then shows a break. After the migrations, an older release refuses to start, because startup rejects an unknown migration history. To roll back, keep the approved Valkey process and its state, restore the SQL dump and the file bytes, and run the earlier release. For a new or restarted Valkey process, first do the recovery procedure of that release. After the upgrade, use [Back up a stopped deployment](backup-and-restore.md#back-up-a-stopped-deployment).

**A shared deployment of v1.2.0 or v1.2.1.** Do not start a gateway of this release on these stores before the upgrade. The gateway refuses to start with the error `shared stores require starport upgrade before this release starts`. This refusal changes no store. For v1.2.1, follow [Upgrade a shared deployment of v1.2.1](#upgrade-a-shared-deployment-of-v121). For v1.2.0, refer to [Supported sources](#supported-sources).

**A shared deployment of v1.1.0 or earlier.** This release does not support a direct upgrade. These releases have a different SQL schema or no SQL store.

Instead, keep the deployment on its release. To move to this release, initialize a new deployment on new, empty stores with [Initialize a fresh fleet](../operate-starport/fleet.md#initialize-a-fresh-fleet). Then create the records again in the new deployment.

## Upgrade a shared deployment of v1.2.1

**Audience:** an operator who must upgrade a shared deployment of v1.2.1 to this release in its own stores.

`starport upgrade` converts the records of the deployment in the same stores. It opens the deployment only after the normal capture check passes on the converted stores. Each command records its progress in a private journal directory. If a command stops, run the same command with the same values again.

The upgrade needs a full stop. No gateway serves requests from the stop of v1.2.1 until the first gateway of this release is ready.

### Supported sources

| Source | Support |
| --- | --- |
| v1.2.1 on PostgreSQL, standalone Valkey database 0, and an S3-compatible object store | `starport upgrade` |
| v1.2.0 | Not proved. v1.2.0 has the same SQL migrations as v1.2.1, so the upgrade accepts its schema. But v1.2.0 can write the Valkey key `catalog_remote_generation:v1:current`, and the upgrade refuses that key. The record conversion is proved only on stores that v1.2.1 wrote. |
| v1.1.0 or earlier | Not supported. Initialize a new deployment. Refer to [Shared deployments of earlier releases](#shared-deployments-of-earlier-releases). |
| v1.2.x on MySQL | Not supported. `starport upgrade` refuses it with `upgrade requires PostgreSQL relational storage`. A fleet of this release refuses MySQL. Initialize a new deployment on PostgreSQL. |
| v1.2.x on Valkey cluster mode | Not supported. A fleet of this release refuses Valkey Cluster. Initialize a new deployment on standalone Valkey. |
| v1.2.x on Valkey with file bytes in a local directory, or with SQLite | Not supported. `starport upgrade` refuses both, and the shared recipe of this release refuses both. Initialize a new deployment on the shared recipe. |

v1.2.1 does not delete the v1.2.0 key `catalog_remote_generation:v1:current`. Thus a v1.2.1 deployment that ran v1.2.0 before can hold it. Then `inspect` lists a refusal with the reason `no row of the upgrade prefix table names the key`. Its `key_sha256` is `40ce95564a8499ae47ec57586597a5a838758f16215e61a34bb804de8ccb5611`. This release has no proved upgrade for such stores.

To initialize a new deployment, use [Initialize a fresh fleet](../operate-starport/fleet.md#initialize-a-fresh-fleet). The [fleet requirements](../operate-starport/fleet.md#fleet-requirements) apply to the stores after the upgrade.

### Before you start

- Write the configuration of this release. The upgrade command and each gateway read it:
  - Use the same PostgreSQL database, Valkey database, and object store prefix as the v1.2.1 deployment.
  - Use the same `STARPORT_SECURITY_MASTER_KEY` as the v1.2.1 deployment. The upgrade copies the provider credential records without a change.
  - Set `STARPORT_DEPLOYMENT_ID`. v1.2.1 has no deployment ID. The upgrade writes the converted records into the namespace of this value. Use the same value on each gateway.
  - Set `STARPORT_CONFIG_MANAGEMENT=local`. The upgrade writes no shared configuration revision. A gateway under shared management without a revision refuses to start. To use shared management after the upgrade, refer to [Switch to shared management](#switch-to-shared-management).
- Create a private journal directory with mode `0700`. Its path must be absolute and outside the stores. The upgrade refuses a relative path with `--journal requires an absolute path`. It refuses a directory with a wider mode with an error that ends in `requires owner-only POSIX permissions`. The upgrade does not change the mode.
- Give the journal free space of at least the `journal_bytes` value that `inspect` prints. It equals five times the file object size plus three times the size of the Valkey keys and values.
- Move each object out of the object store prefix that v1.2.1 did not write. The upgrade refuses an object name that v1.2.1 cannot write, such as a name with a path separator. The error starts with `blob: layout upgrade refuses the object`.
- Select an operation ID, a fencing evidence reference, and a master key reference. Each `starport upgrade` command requires the master key reference in `--key-reference`. Refer to [Recovery terms](backup-and-restore.md#recovery-terms).
- Get the gateway API key of each account that has batches.
- Set `STARPORT_URL` to the URL of a gateway of this release. Put an admin gateway API key in `$STARPORT_ADMIN_KEY`. Refer to [Use an admin gateway API key](../start/keys-and-roles.md#use-an-admin-gateway-api-key).

### Steps

1. With the v1.2.1 gateway, list the batches of each account with `GET /v1/batches`.
2. Cancel each batch that has not ended with `POST /v1/batches/{batch_id}/cancel`. The upgrade cannot convert a batch that has not ended. For such a batch, `inspect` exits with an error, and `run` stops at the `convert` step.
3. Wait until `GET /v1/batches/{batch_id}` shows that each cancelled batch ended. Lines that run at the cancel continue until they end.
4. Stop every v1.2.1 process: each gateway, each background worker, and each source acquisition process. Fence each process so that it cannot start again.
5. Dump each store with its own tools:
   - a `pg_dump` of the PostgreSQL database
   - a snapshot of Valkey database 0
   - a copy of the object store prefix

   Keep the dumps outside the stores. After the `approve` step, the dumps are the only recovery path.
6. Rotate the Valkey and PostgreSQL credentials. Put the new credentials only in the configuration of this release. The stores cannot stop a v1.2.1 process that still has valid credentials. No command checks the rotation.
7. Install this release on each host. Do not start a gateway of this release.
8. Close each other client of the stores, such as a connection pooler, a monitor, or a `psql` session. The `run` command refuses when another client has a connection to the same Valkey database or PostgreSQL database.
9. Set the values of this upgrade:

   ```bash
   export OPERATION="upgrade-2026-12-03"
   export JOURNAL="/private/upgrade-journal"
   export FENCE_REF="change-1234"
   export KEY_REF="aws-secrets-manager:my-master-key"
   ```

10. Inspect the stores:

    ```bash
    starport upgrade inspect --operation "$OPERATION" --journal "$JOURNAL" --key-reference "$KEY_REF" --json
    ```

    `inspect` identifies the source release and converts the records in memory. It writes to no store, and it writes no journal record. It makes a temporary directory in the journal directory and removes it before it exits. The result has these fields:

    | Field | Contents |
    | --- | --- |
    | `sources` | The record count of each key prefix. |
    | `refusals` | Each record that stops the run, with `key_sha256`, `record_sha256`, and `reason`. |
    | `writes` | The planned writes of each step. |
    | `journal_bytes` | The journal disk estimate. |
    | `unchecked` | The checks that only `run` does: the other clients, the team budget conversion in SQL, and the reference check of the converted records. |

    `inspect` exits with status `0` when `refusals` is not empty. Read `refusals`, correct each refusal, and then run `inspect` again. If the converter refuses a record, such as a batch that has not ended, `inspect` exits with status `1` and an error that starts with `dry-run conversion:`.

11. Run the upgrade:

    ```bash
    starport upgrade run --operation "$OPERATION" --journal "$JOURNAL" --fence-evidence "$FENCE_REF" --key-reference "$KEY_REF" --json
    ```

    `run` does these steps in sequence:

    | Step | Action |
    | --- | --- |
    | `fence` | Refuses when another client is connected to the Valkey database or the PostgreSQL database. Refuses each record that `inspect` lists in `refusals`. Records the fencing evidence and the digest of the unprefixed Valkey keys. |
    | `sql-schema` | Applies the SQL migrations of this release. |
    | `closed-boundary` | Writes a closed recovery approval at epoch 1. |
    | `capture-source` | Writes a capture of the v1.2.1 stores into the journal. |
    | `convert` | Converts the records of each owner and the team budgets in SQL. Checks the references of the converted records. |
    | `install-kv` | Writes the converted records into the deployment namespace of the same Valkey database. The unprefixed keys stay. |
    | `install-files` | Writes each file object at its address in this release, and writes the layout receipt. Then it deletes each original object. |
    | `proof` | Runs the normal capture check on the stores. The result must equal the converted records. |
    | `approve` | Opens the recovery approval. The approval holds a permission for the first catalog publication. The first gateway start consumes this permission. |

    Without `--json`, `run` first prints the instruction to rotate the credentials and stop every v1.2.x process. Then it prints the status of each step. With `--json`, it prints one object, `{"command": "upgrade run", "result": …}`.

    If `run` stops, run the same command with the same values again. `run` skips each step that it completed. A different `--key-reference` or `--fence-evidence` value refuses with `upgrade flags differ from the journal`. `run` also refuses a store that does not agree with the journal.

12. Start one gateway of this release, and check `/health/ready`.
13. Start the other gateways, and check `/health/ready` on each.
14. Delete the unprefixed v1.2.1 keys:

    ```bash
    starport upgrade finish --operation "$OPERATION" --journal "$JOURNAL" --key-reference "$KEY_REF" --json
    ```

    `finish` refuses until each of these conditions is true. A refusal changes no store.

    | Condition | Error text when the condition is false |
    | --- | --- |
    | `run` completed the operation. | `upgrade operation is not complete` |
    | The recovery approval of the stores is still the approval of this operation. | `the recovery witness does not hold this operation's approval` |
    | The first gateway start consumed the permission of the `approve` step. | `start the gateway on the upgraded stores before upgrade finish: the first catalog publication has not used the approval` |

    For the third error, wait until the catalog status shows an accepted generation. Refer to the expected result below. Then run `finish` again.

    `finish` deletes each unprefixed key whose value digest equals the capture of `run`. It keeps each key with a changed value. It prints the `deleted`, `kept`, and `absent` counts. A second `finish` deletes nothing.

    A recovery that replaces the approval of this operation before `finish` makes `finish` refuse each time. The unprefixed v1.2.1 keys then stay in the Valkey database. A gateway of this release does not read them.

15. Keep the journal and the dumps until you capture a backup set of this release. Refer to [Back up a stopped deployment](backup-and-restore.md#back-up-a-stopped-deployment).

**Expected result:** `run` exits with status `0` after the `approve` step. `/health/ready` returns `200` on each gateway. The catalog status shows an accepted generation:

```bash
curl --fail-with-body -sS -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
  "$STARPORT_URL/api/v1/admin/catalog/status" | jq -e '.route_validation.accepted.generation_id'
```

`finish` exits with status `0`.

**If it fails:**

- `starport upgrade` refuses a configuration without PostgreSQL, Valkey, the object store file backend, or `STARPORT_SECURITY_MASTER_KEY`. It opens no store. Correct the configuration.
- `inspect` or `run` refuses an unknown source with `upgrade source is not a supported release`. The refusal changes nothing. Compare the stores with [Supported sources](#supported-sources).
- `inspect` refuses a batch that has not ended. `inspect` changed no store. Start v1.2.1 with the new credentials, and do steps 1 to 8 again. Then run `inspect` again.
- `run` stops at the `convert` step because of a batch that has not ended. Roll back the operation. Start v1.2.1 with the new credentials, and do steps 1 to 8 again. Then run `inspect`, and run `run` with a new operation ID.
- `run` refuses another client with `upgrade fence is open`. Close that client, and run the same command again.
- `run` stops before `approve`. Correct the reported cause, and run the same command with the same values again. To stop the upgrade, roll back.
- A gateway of this release refuses to start with `shared stores require starport upgrade before this release starts`. The refusal changes no store. The rest of the error tells the state of the stores:

  | Error text | State | Action |
  | --- | --- | --- |
  | `relational storage has the v1.2 schema and no recovery record` | No `run` changed the stores. | Do this procedure from step 1. |
  | `relational storage has <n> migrations and no recovery record` | A `run` stopped after the `sql-schema` step. | Run `starport upgrade run` with the same values. |
  | `the recovery record of deployment "<id>" is closed at epoch 1, and no approval opened it` | A `run` stopped before `approve`, or a rollback completed. | After a stop, run `starport upgrade run` with the same values. After a rollback, use a new operation ID. |

### Roll back

`starport upgrade rollback` works only before the `approve` step. Thus you can roll back only after a `run` that stopped or refused before `approve`. After `approve`, or after the first gateway start, the only recovery is the dumps from step 5.

1. Roll back the operation:

   ```bash
   starport upgrade rollback --operation "$OPERATION" --journal "$JOURNAL" --key-reference "$KEY_REF" --json
   ```

   `rollback` deletes the namespaced keys that the upgrade wrote. It restores each original file object. Then it deletes the objects at the new addresses and the layout receipt. It restores the team rows in SQL. If `run` changed the SQL schema, `rollback` applies the remaining migrations of this release. Then it writes the closed recovery approval at epoch 1. v1.2.1 runs on this schema with this approval.

   `rollback` accepts `--fence-evidence`, but it does not compare `--fence-evidence` or `--key-reference` with the journal. After `approve`, `rollback` refuses with `upgrade rollback is not available after the commit step`.

2. Start v1.2.1 with the new credentials.

After a rollback, v1.2.1 can write to the stores again. A later upgrade thus needs a new operation ID. A `run` with the rolled-back operation ID refuses with `upgrade operation was rolled back`. A gateway of this release refuses the stores after a rollback.

To recover after `approve`, stop every gateway of this release. Restore the PostgreSQL dump, the Valkey snapshot, and the object store copy. Then start v1.2.1 with the new credentials.

### After the upgrade

- A video job from v1.2.1 that settles after the upgrade records its usage without a cost. The usage record shows `cost_unavailable_reason`, and the job charges no budget.
- A running video job from v1.2.1 that is older than one hour gets no automatic poll. Send `POST /v1/videos/{video_id}/reconcile` for each such job. Refer to [Polling](../api-compatibility/video-jobs.md#polling).
- The first gateway start consumes the catalog publication permission of the `approve` step. Each later publication follows the normal catalog rules.
- A gateway of this release refuses stores that `run` did not complete. Its error starts with `shared stores require starport upgrade before this release starts`.

**Related settings:** `STARPORT_DEPLOYMENT_ID`, `STARPORT_SECURITY_MASTER_KEY`, `STARPORT_CONFIG_MANAGEMENT`, `STARPORT_STORAGE_VALKEY_URL`, and `STARPORT_FILES_BACKEND`.
