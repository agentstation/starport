---
title: Run a central Starmap server
area: operate-starmap
order: 1
summary: Run one Starmap server that follows a catalog source and serves the catalog to each Starport replica.
---

A central Starmap server reads the catalog source once and serves each Starport replica. The fleet then sends no catalog request to GitHub. This topic covers the server settings, the source, authentication, and publication to the replicas.

## Server configuration

`starmap serve` starts the server. The default address is `localhost:8080`. `--host` and `--port` override `STARMAP_SERVER_HOST` and `STARMAP_SERVER_PORT`.

| Setting | Purpose |
| --- | --- |
| `STARMAP_STATE_ROOT` | The process state root. It holds the identity store in its `admin` directory. By default it also holds the catalog store and the runtime directory. Put it on a persistent volume. Use the same value for the `starmap admin` commands and `starmap serve`. |
| `STARMAP_STATE_DIR` | The runtime directory: runtime state, retained generations, and the instance seed. The default is `catalog/runtime/<instance>` in the state root. If you set it outside the state root, put it on a persistent volume too. |
| `STARMAP_CATALOG_WORKSPACE_PATH` | Catalog files that an operator maintains. It is not the state directory. |
| `--rate-limit` | Requests each minute from one address. The default is `100`. `0` turns off the limit. |
| `--sse-heartbeat-interval` | The stream heartbeat. Keep the default, because each replica expects it. |

One server on a plain persistent volume is a single-writer design. Two active servers need a store that supplies the refresh lease and a conditional write on the generation record. Do not run two active servers on one shared filesystem volume.

## Source updates

The server reads its own catalog source and can run its own provider acquisition. Acquisition is the read of provider model lists that makes a new catalog generation.

| Setting | Effect on the server |
| --- | --- |
| `STARMAP_CATALOG_SOURCE` | The source kind of the server. The values are the same as in Starport. |
| `STARMAP_CATALOG_SOURCE_POLL_INTERVAL` | The check period of the source |
| `STARMAP_CATALOG_ACQUISITION_INTERVAL` | The period of scheduled provider observations |
| `STARMAP_CATALOG_ACQUISITION_ENABLED` | `false` stops scheduled provider observations. An explicit refresh still runs each permitted acquisition input. |
| `STARMAP_CATALOG_ACQUISITION_SOURCES` | Selects the permitted acquisition inputs. An explicit empty value turns off each input, also for an explicit refresh. |
| `STARMAP_CATALOG_SOURCE_TOKEN` | A GitHub token that raises the rate limit of the channel |

## GitHub disabled

To stop GitHub requests from the server, set `STARMAP_CATALOG_SOURCE=embedded` or `STARMAP_CATALOG_SOURCE=file`. Neither kind contacts a host. To stop each provider request too, set `STARMAP_CATALOG_ACQUISITION_SOURCES=` with an empty value. `STARMAP_CATALOG_ACQUISITION_ENABLED=false` alone stops only the scheduled observations.

```dotenv
STARMAP_CATALOG_SOURCE=file
STARMAP_CATALOG_ACQUISITION_ENABLED=false
STARMAP_CATALOG_ACQUISITION_SOURCES=
```

## Authentication

The server has two authentication modes. The mode depends on the role of the server.

| Mode | Use it when | Credential that a replica sends |
| --- | --- | --- |
| Server identities | The server is an authority origin (`STARMAP_CATALOG_AUTHORITY_ORIGIN`), or it follows another Starmap server (`STARMAP_CATALOG_SOURCE=starmap`). This mode is necessary for these servers. | A subscriber credential from `starmap admin create` |
| Shared server API key | The server follows the `public`, `github`, `file`, or `embedded` source, and it is not an authority origin | The value of `API_KEY` on the server |

An authority origin is a server that issues catalog permission for one authority. A subscriber is an identity that can read the catalog and its update stream. An administrator is an identity that can also create, rotate, and revoke identities.

With server identities, `starmap admin init` writes an identity store in the `admin` directory of the state root, `STARMAP_STATE_ROOT`. It does not use `STARMAP_STATE_DIR`. When that directory exists, `starmap serve` turns on authentication and checks each request against its identities. It then ignores `API_KEY`. An authority origin or a server that follows another Starmap server does not start without the identity store.

Keep these credential groups in separate secrets.

| Credential | Name | Purpose |
| --- | --- | --- |
| Administrator credential | `STARMAP_ADMIN_TOKEN` for the `starmap admin` commands | Creates, rotates, and revokes identities |
| Subscriber credential or server API key | `STARPORT_CATALOG_SOURCE_API_KEY` for the replicas | The value that a replica sends |
| Source token | `STARMAP_CATALOG_SOURCE_TOKEN` | Reads the GitHub channel |
| Provider credentials | The provider names, for example `OPENAI_API_KEY` | Acquisition inputs of the server |

The health, readiness, and OpenAPI routes need no credential. A provider credential never acts as a server credential. Starport sends `STARPORT_CATALOG_SOURCE_API_KEY` in the `Authorization: Bearer` header.

## Publication to replicas

In the `automatic` source refresh mode, a replica opens one stream connection to the server at its first source read. In the `manual` mode, a replica reads the server once for each refresh run and opens no stream. In a fleet, the replica that holds the catalog lease reads the source. The server sends each new publication on that stream, so a push hop adds no poll interval to the freshness age. A stream that fails three times in a row falls back to a poll.

A `401` or a `403` from the server stops the subscription of the replica. Starport has no channel that tells the subscription about a new credential. Correct `STARPORT_CATALOG_SOURCE_API_KEY` as in step 5 of the procedure below, and then restart the replica.

| Route | Reports |
| --- | --- |
| `GET /api/v1/health` | Process liveness only |
| `GET /api/v1/ready` | Catalog readiness and the connected runtime fields |
| `GET /api/v1/catalog/source-chain` | The hop list from the server to the origin |

On the server, alert on `channel_freshness`, `source_check_freshness`, and `fallback` in the readiness response. On a replica, alert on `/health/ready` and on the accepted generation. Refer to [Freshness alerts](../operate-starport/catalog-updates.md#freshness-alerts).

## Connect replicas to a central server

**Audience:** An operator who runs a Starport fleet and one Starmap server.

**Before you start:**

- Install the Starmap binary on the server host.
- Create a persistent volume for `STARMAP_STATE_ROOT`.
- Put a TLS reverse proxy in front of the server. `starmap serve` listens on plain HTTP, and Starport refuses a plain HTTP source URL that is not a loopback address. The external HTTPS URL of the proxy is the replica source URL. This procedure uses `https://starmap.internal.example`.
- Have a secret store for the server credentials.
- Install `jq`.

**Steps:**

1. Set `STARMAP_STATE_ROOT` to a directory on the persistent volume, and set the source settings on the server. Use the same `STARMAP_STATE_ROOT` for `starmap admin init`, `starmap admin create`, and `starmap serve`. A different value gives the server an empty identity store.
2. Make the server credential. Use the step for the authentication mode of the server.

   - Server identities: stop the server, if it runs. Then initialize the identity store. The command prints the administrator credential once. Put the `credential` value in the secret store.

     ```bash
     starmap admin init --id operator
     ```

     Set `STARMAP_ADMIN_TOKEN` from the secret store. Then create a subscriber identity for the fleet, and put its `credential` value in the secret store.

     ```bash
     starmap admin create --id starport-fleet --role subscriber
     ```

   - Shared server API key: put a long random value in the secret store, and supply it to the server process as `API_KEY`.

3. Start the server on the loopback address behind the proxy. With server identities, the server turns on authentication without `--auth`.

   ```bash
   starmap serve --auth --host 127.0.0.1 --port 8080
   ```

4. Configure the proxy to send `https://starmap.internal.example` to `http://127.0.0.1:8080`.
5. Set the source settings. Supply the subscriber credential or the server API key from the secret store as `STARPORT_CATALOG_SOURCE_API_KEY`. These settings have deployment scope. Under shared management, the default of the Valkey recipe, set them where you run `starport config apply`, and write them as the next shared revision. Refer to [Change shared catalog settings](../configure/precedence.md#change-shared-catalog-settings). Under local management, set them on each replica.

   ```dotenv
   STARPORT_CATALOG_SOURCE=starmap
   STARPORT_CATALOG_SOURCE_URL=https://starmap.internal.example/api/v1
   ```

6. Restart each replica.
7. Read the server readiness and the server manifest. Then read the readiness and the catalog status of one replica. Set `$STARPORT_CATALOG_SOURCE_API_KEY` from the secret store. Set `$STARPORT_URL` to the replica address, and get an [admin gateway API key](../start/keys-and-roles.md#use-an-admin-gateway-api-key) in `$STARPORT_ADMIN_KEY`.

   ```bash
   STARMAP="https://starmap.internal.example/api/v1"
   rm -f manifest.json status.json
   curl -fsS -o /dev/null "$STARMAP/ready" &&
     ANONYMOUS=$(curl -sS -o /dev/null -w '%{http_code}' "$STARMAP/catalog/manifest") &&
     { [ "$ANONYMOUS" = 401 ] || { echo "FAIL: the manifest route answered $ANONYMOUS without a credential"; false; }; } &&
     curl -fsS -o manifest.json -H "Authorization: Bearer $STARPORT_CATALOG_SOURCE_API_KEY" "$STARMAP/catalog/manifest" &&
     jq -er '.generation_id | select(length > 0)' manifest.json &&
     curl -fsS -o /dev/null "$STARPORT_URL/health/ready" &&
     curl --fail-with-body -sS -o status.json -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
       "$STARPORT_URL/api/v1/admin/catalog/status" &&
     jq '{source: .runtime.source_kind, lease: .runtime.lease, source_health, check: .freshness.source_check, accepted: .route_validation.accepted.generation_id}' status.json &&
     jq -e '.runtime.source_kind == "starmap" and .route_validation.state == "accepted" and (.route_validation.accepted.generation_id // "") != ""' status.json
   ```

8. To prove that a replica accepts a new server publication, check a known fact of that publication on the replica that shows `"lease": "lease_held"`, or `"lease_not_required"` on a single gateway. In the `manual` mode, start a [refresh run](../operate-starport/catalog-updates.md#refresh-the-catalog-and-read-the-run) first. Use the check for the startup policy of the replica.

   - The default policy: Starport makes its own generation from the server generation, so the two IDs are different. Set `EXPECTED_MODEL` to the ID of a model that the new server generation adds. Get a gateway API key with the `models:read` scope in `$STARPORT_API_KEY`, from an account that the model access policy lets read that model. The [discovery route](../catalog-lifecycle/discovery.md) lists the models of the accepted head.

     ```bash
     EXPECTED_MODEL="<model-that-the-new-server-generation-adds>"
     rm -f discovery.json
     curl --fail-with-body -sS -o discovery.json -H "Authorization: Bearer $STARPORT_API_KEY" \
       "$STARPORT_URL/api/v1/catalog/discovery" &&
       jq -e --arg model "$EXPECTED_MODEL" 'any(.models[]; .id == $model)' discovery.json
     ```

   - The `require_authority` policy: the replica keeps the generation ID of the authority. Read the manifest again, and compare its ID with the accepted head.

     ```bash
     rm -f manifest.json status.json
     curl -fsS -o manifest.json -H "Authorization: Bearer $STARPORT_CATALOG_SOURCE_API_KEY" "$STARMAP/catalog/manifest" &&
       curl --fail-with-body -sS -o status.json -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
         "$STARPORT_URL/api/v1/admin/catalog/status" &&
       jq -e --slurpfile manifest manifest.json '.route_validation.state == "accepted" and .route_validation.accepted.generation_id == $manifest[0].generation_id' status.json
     ```

**Expected result:** `starmap admin init` and `starmap admin create` each print one JSON object with `id`, `audience`, and `credential`. The step 7 block prints the generation ID of the server, the replica status, and `true` on the last line.

The step 7 block proves the credential: the manifest route refuses a request without a credential with `401`, and it accepts the replica credential. If the server runs without authentication, the block prints a `FAIL` line. The server readiness route is public, and a replica stays ready on its accepted head. The last line proves that the replica reads the `starmap` source and routes on an accepted head.

The replica status does not prove a current read of the server. After one successful read, `source_health` can stay `ok` and `check` can stay `current` while the server fails. A changed accepted ID is also not a proof, because the provider observations of the replica change it too.

The step 8 check prints `true` when the replica routes on the new publication. If it prints `false`, wait one source poll interval or start a refresh run, and run the check again. A `rejected` validation state means that Starport refused the generation. Read [Catalog failures](../troubleshoot/catalog-failures.md#rejected-generation).

**If it fails:**

- A non-loopback source URL must use HTTPS. Put the TLS reverse proxy in front of the server.
- `starmap serve` stops with a message about `starmap admin init`: the server is an authority origin or follows another Starmap server. Initialize the identity store, and start the server again.
- A `401` from the server means that the replica credential is not a valid subscriber credential or does not match `API_KEY`. Correct it, and restart the replica.
- Read [Catalog failures](../troubleshoot/catalog-failures.md).

**Related settings:**

- `STARPORT_CATALOG_SOURCE_MAX_HOPS` limits the publication chain. The default is `8`.
- `STARPORT_CATALOG_ACQUISITION_ENABLED=false` stops scheduled provider observations. To keep the replicas off the provider APIs, also set `STARPORT_CATALOG_ACQUISITION_SOURCES=` with an empty value. Both settings have deployment scope, as in step 5.
- Refer to [Catalog source topologies](../architecture/topologies.md).
