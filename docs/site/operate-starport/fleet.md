---
title: Initialize and run a fleet
area: operate-starport
order: 6
summary: Approve fresh shared stores for a fleet, start the first replica, add replicas, recover after a Valkey promotion, and understand catalog retention in shared storage.
---

A fleet is two or more gateways that share one deployment. The replicas share Valkey, PostgreSQL, and object storage. Each replica keeps its own local state directory and local admin token.

`$STARPORT_URL` is the address of a replica, for example `http://127.0.0.1:7827`. `$STARPORT_ADMIN_KEY` is an admin gateway API key. Refer to [Keys and roles](../start/keys-and-roles.md#use-an-admin-gateway-api-key).

## Fleet requirements

| Requirement | Value |
| --- | --- |
| Key-value store | Standalone Valkey with one primary. Valkey Cluster is refused. |
| SQL store | PostgreSQL. Badger, SQLite, and MySQL are refused for a fleet. |
| File bytes | Object storage. Shared storage refuses local file bytes. |
| Deployment | The same `STARPORT_DEPLOYMENT_ID` on each replica |
| Secrets | The same master key and credential sources on each replica |
| Local state | One private directory for each replica, never shared |

## Approval and the recovery epoch

The shared stores hold an approval record. A gateway opens the deployment only while the approval is open. `starport fleet init` writes the first approval. `starport backup close` closes the approval before a backup or a recovery.

The recovery epoch is a counter in the approval record in PostgreSQL. `starport backup close` increases it when the command closes an open approval. When the approval is already closed, the command returns the current record, and the epoch does not change. On a deployment with no approval record, the command writes a closed record at epoch 1. Each approval names its epoch, so an earlier approval cannot open the deployment again.

`starport fleet init` approves fresh stores only. It refuses stores that hold application records or an earlier approval. It does not migrate data, approve a restored backend, or start a gateway.

Never delete approval records or catalog keys to force a fresh initialization. The command never clears records and never accepts a replacement backend automatically.

## Catalog retention in shared storage

Starport keeps catalog generations in Valkey for the fleet. Collection never removes protected content. Protected content includes the current publication, the accepted publication, accepted rollback history, and active readers. Accepted history keeps up to 32 generation IDs.

| Limit | Value |
| --- | --- |
| Retained publications | 96 |
| Reader claims | 256 |
| Encoded retained and staged bytes | 2 GiB |

At the publication limit or the byte limit, the store refuses another upload. At the reader claim limit, a replica cannot place a new reader claim, so it cannot load a pinned generation. Replicas still load the accepted head, which needs no reader claim. Collection runs each hour on its own, and Starport has no command that starts it. No catalog chunk expires by time. Maintenance does not run on inference requests.

To make space, release protected generations. Then wait for the next collection, and try again:

- **Reader claims:** While `STARPORT_CATALOG_GENERATION_PIN` has a value, each replica holds a reader claim on the pinned generation. To release the claims, clear the pin or change it in the shared configuration, and restart each replica with a graceful shutdown. Refer to [The generation pin](catalog-updates.md#the-generation-pin). A graceful shutdown tries to release the claim. If the release fails, the shutdown reports an error, and the claim stays. No claim expires. A replica that stops without a graceful shutdown keeps its claim, and Starport has no command that removes it.
- **Accepted history:** Accepted history keeps the 32 most recent accepted generations. When the fleet accepts a new generation, the oldest generation leaves the history.
- **Publications:** The current publication and the accepted publication stay protected. The gateway that runs the collection also protects its active generation and its embedded generation.

## Initialize a fresh fleet

**Audience:** An operator who starts a new fleet on empty shared stores.

**Before you start:**

- Stop each gateway and each schema writer that can reach the stores.
- Prepare an empty Valkey database, an empty PostgreSQL schema, and an object storage bucket.
- Give the PostgreSQL account permission to read and lock each table in the schema.
- Put each credential in the configured secret source.
- Choose a stable operation ID and an audit reference that holds no secret.

**Steps:**

1. Set the same storage settings and deployment ID that the gateways will use.
2. Approve the fresh stores.
3. Write the first shared configuration revision.
4. Create the first gateway API key in configured storage. Keep the printed key in your credential store.
5. Rotate the local admin token. A gateway on an address that the network can reach does not start with the first-boot token. Refer to [Authentication and the local admin token](authentication.md#gateway-api-keys-and-the-local-admin-token).
6. Start the first replica.

```dotenv
STARPORT_DEPLOYMENT_ID=<deployment-id>
STARPORT_STORAGE_MODE=valkey
STARPORT_STORAGE_SQL_MODE=postgres
STARPORT_FILES_BACKEND=objectstore
```

```bash
starport fleet init --operation "initial-deployment" --evidence "<audit-reference>" --json
starport config init --shared --yes
starport auth bootstrap --name "primary-admin"
starport auth rotate --no-secret
starport serve
```

Run `starport config init --shared` without `--yes` to preview the namespace and checksum first.

**Expected result:** The `fleet init` result names the deployment, the recovery epoch, the backend identity, and the audit reference. Without `--json`, it says `Approved fresh fleet <deployment> at recovery epoch <n>.` The gateway starts and reads the shared configuration revision.

**Verification:**

```bash
rm -f status.json
starport doctor --probe --json | jq -e '.ok' &&
  curl -fsS "$STARPORT_URL/health/ready" &&
  curl --fail-with-body -sS -o status.json -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
    "$STARPORT_URL/api/v1/admin/catalog/status" &&
  jq '{usable: .runtime.usable, accepted: .route_validation.accepted.generation_id}' status.json &&
  jq -e '.runtime.usable == true and (.route_validation.accepted.generation_id // "") != ""' status.json ||
  echo "FAIL: a fleet check failed"
```

The first command prints `true`. The readiness check prints `"status":"ok"`. The status shows `"usable": true` and the generation ID of the accepted head, the last line is `true`, and no line starts with `FAIL`. Do not use `runtime.fallback` for this check. With a source other than `embedded`, it stays `true` until the replica keeps a generation from its upstream source, also when the replica serves the fleet catalog.

**If it fails:** Correct the reported failure, and then run the same command with the same operation ID. A retry works only while SQL is empty and Valkey holds only the claim of that operation. A completed initialization refuses a second fresh initialization. An uncertain SQL response does not prove a failure, because the approval can exist.

**Related settings:**

- Refer to [Storage backends](../storage/backends.md).

## Add a replica

Use the same configuration on the new host, with a new private local state directory, its own `STARPORT_INSTANCE_ID`, and its own `STARPORT_SCHEDULER_IDENTITY` when you set one. Do not run `fleet init` or `auth bootstrap` again, because the fleet already has its approval and its first gateway API key. Run `starport auth rotate --no-secret` on the new host to make its local admin token, and then run `starport serve`.

To check the replica, run `starport doctor --probe --json | jq -e '.ok'` on its host. It prints `true` and returns a zero status. Then send `GET /health/ready` to its address with `curl -fsS`. Each replica uses the fleet catalog and the shared gateway API keys.

## Recover after a Valkey restart or promotion

Starport writes rate-limit counters to Valkey. After a Valkey restart or a promotion to a replica, a counter write can reach a Valkey process that the approval does not name. Then the gateway fences itself. It withdraws admission for each gateway API key, and it does not open it again while the process runs. A restart of the gateway does not repair this state.

**Audience:** An operator whose fleet stops serving after a Valkey restart or promotion.

**Before you start:**

- Make sure that you see these symptoms:
  - Each request with a gateway API key gets `503` with `server_error`, the message `Authorization is temporarily unavailable`, and `Retry-After: 1`.
  - `GET /health/ready` returns `503` with `not_ready`.
  - A new gateway does not start.
- Make sure that the fleet uses Valkey, PostgreSQL, and object storage. Other backends refuse adoption.
- Complete the **Before you start** list of [Adopt a populated deployment in place](../storage/backup-and-restore.md#adopt-a-populated-deployment-in-place). It includes the private directories, a new catalog state directory, and the fencing proof.
- Accept that Starport cannot find an acknowledged write that Valkey lost in the restart or the promotion. Adoption copies no record, so a lost write stays lost.

**Steps:**

1. Fence every writer externally: each gateway, each background worker, each source acquisition process, each database writer, and the old Valkey primary. `starport backup close` does not stop a process.
2. Do steps 2 through 9 of [Adopt a populated deployment in place](../storage/backup-and-restore.md#adopt-a-populated-deployment-in-place). These steps close the approval, capture the live deployment, record the identity of the current Valkey process, write the history package, and prepare, activate, and inspect the adoption. Step 6 gets the prior approval from the output of `backup close`.
3. Start a fresh gateway with the same configuration and the new state directory.
4. Remove the external fences only after the checks in **Verification** pass.

**Expected result:** The fresh gateway opens the adopted stores and serves requests again.

**Verification:**

```bash
rm -f models-headers.txt
curl -fsS -o /dev/null "$STARPORT_URL/health/ready" &&
  curl --fail-with-body -sS -D models-headers.txt -o /dev/null \
    -H "Authorization: Bearer $STARPORT_ADMIN_KEY" "$STARPORT_URL/v1/models" &&
  grep -iE '^HTTP|^x-ratelimit' models-headers.txt &&
  echo "PASS: the gateway is ready and admits the key" ||
  echo "FAIL: the gateway is not ready or refused the key"
```

The last line starts with `PASS`. The readiness route and the request with a gateway API key both return `200`. When a rate rule applies to the key, the response has `X-RateLimit-*` headers, which prove that the counter writes work again. Without a rate rule, no `X-RateLimit-*` line shows, and an admitted request is the proof.

**If it fails:** Keep every external fence. A failed step does not prove that approval is closed, because activation can open approval before it reports an error. A failure before the first claim changes no record, object, or file. Keep the evidence of a failure after the claim, and run the step again with the unchanged request and the retained digests. Refer to [Back up and restore](../storage/backup-and-restore.md).

**Related settings:**

- `STARPORT_CATALOG_STATE_DIR` sets the catalog state directory.
- Refer to [Storage backends](../storage/backends.md).
