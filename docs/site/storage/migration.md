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
| A shared deployment of v1.2.1 or earlier to this release | Not supported. Refer to [Shared deployments of earlier releases](#shared-deployments-of-earlier-releases). |

## Move the catalog runtime directory

**Audience:** an operator who must put the catalog runtime of one instance on a different volume or path.

**Before you start:**

- Stop the gateway of this instance.
- Get the scheduler identity of the original runtime. Starport has no command that prints it:
  - If the configuration sets `STARPORT_SCHEDULER_IDENTITY`, use that value.
  - If the original runtime has no ownership record, `prepare` cannot verify an identity. Select a new, stable value. The `--json` result then shows `identity_verified` as `false`.
  - If the original runtime has an ownership record and the configuration does not set the identity, the runtime derives its identity from a private seed in its directory. `prepare` refuses each other value, and Starport has no command that prints the derived value. Keep that runtime at its current path.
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
   starport config effective --json | jq '.management'
   ```

   The command prints `"shared"`. Refer to [Shared management](../configure/precedence.md#shared-management).

## Shared deployments of earlier releases

This section is the upgrade procedure for a shared deployment. Complete it before you promote a new catalog baseline. Release v1.3.0 and later keep each Valkey record under a deployment namespace, `{starport:v1:<base64url-deployment-id>:}kv:`. A shared deployment of v1.2.1 or earlier keeps its Valkey records without this prefix. A gateway of this release does not read or copy unprefixed records.

**A shared deployment of v1.3.0 or later.** It uses the namespace of this release. Upgrade every replica together:

1. Stop every replica.
2. Install this release on every replica.
3. Start one replica. At startup, it applies the new relational schema migrations. Check `/health/ready`.
4. Start the other replicas, and check `/health/ready` on each.

Do not run replicas of two releases in one fleet. A replica of an older release writes audit records without a chain position, and the audit chain then shows a break. After the migrations, an older release refuses to start, because startup rejects an unknown migration history.

To keep a backup before the upgrade, follow [Back up a stopped deployment](backup-and-restore.md#back-up-a-stopped-deployment). The backup closes recovery approval, so a shared gateway then refuses to start. After the upgrade, open the deployment with [Adopt a populated deployment in place](backup-and-restore.md#adopt-a-populated-deployment-in-place).

**A shared deployment of v1.2.1 or earlier.** This release does not support a direct upgrade. The backup commands need the current relational schema, and the PostgreSQL schema of v1.2.1 does not have the recovery approval table. Starport has no supported command that prepares that schema for a capture. Do not start a gateway of this release on these stores.

Instead, keep the deployment on its release. To move to this release, initialize a new deployment on new, empty stores with [Initialize a fresh fleet](../operate-starport/fleet.md#initialize-a-fresh-fleet). Then create the gateway API keys, accounts, provider credentials, and other records again in the new deployment.
