---
title: Imports and the air-gapped mirror
area: operate-starmap
order: 2
summary: Supply catalog facts from a local workspace or from a catalog file that an operator moves into an air-gapped network.
---

A gateway can get catalog facts without a request to GitHub. This topic covers local imports from a workspace and the air-gapped mirror that uses the `file` source.

## Local imports

A workspace holds catalog files that an operator writes and reviews. Starmap reads the workspace as a local acquisition input.

```text
<workspace>/
  providers.yaml
  providers/<provider-id>/models/<model>.yaml
  providers/<provider-id>/logo.svg
  authors/<author>/models/<slug>.yaml
```

| Setting | Effect |
| --- | --- |
| `STARPORT_CATALOG_WORKSPACE_PATH` | The workspace directory. It is never the state directory. |
| `STARPORT_CATALOG_ACQUISITION_SOURCES` | `local_catalog` permits the workspace input. |
| `STARPORT_CATALOG_NETWORK_MODE` | `offline` stops catalog network requests and keeps local imports. |

A workspace can be on a shared volume. `STARPORT_CATALOG_STATE_DIR` must stay on local disk, one directory for each process. Startup refuses a state directory that is equal to the workspace path.

## The air-gapped mirror

In an air-gapped network, no host inside the boundary reaches GitHub or a provider. A process outside the boundary gets a release and its verification bundle. An operator verifies the release and moves the catalog file across the boundary.

The `file` source reads one canonical catalog payload from local disk. The file can have at most 64 MiB. Starmap decodes and validates the payload when the file changes. A changed payload gives a new generation ID. A change to the acquisition settings also gives a new ID, so an ID change alone does not prove that the gateway read a new file. The file modification time sets the catalog age and the channel age.

The `file` source does not verify a publisher signature. Verify the release outside Starmap before the transfer, for example with `gh attestation verify`. A file that does not decode leaves the accepted head unchanged.

## Freshness of a mirror

Set `STARPORT_CATALOG_SOURCE_MAX_AGE`, the freshness threshold, to the transfer cadence. A late transfer then shows `warn` and later `critical` in `freshness.catalog`. The accepted head keeps each route at either grade. Pair the freshness alert with the transfer schedule.

## Set up an air-gapped mirror

**Audience:** An operator who runs Starport in a network with no route to the internet.

**Before you start:**

- Get a host outside the boundary with the GitHub CLI.
- Agree on a transfer cadence and a transfer method.
- Choose an absolute path for the catalog file on each gateway host.
- Set `$STARPORT_URL` to the gateway address, and get an [admin gateway API key](../start/keys-and-roles.md#use-an-admin-gateway-api-key) in `$STARPORT_ADMIN_KEY`.

**Steps:**

1. Outside the boundary, download the catalog release and its verification bundle.
2. Verify the release with `gh attestation verify`. The trust guide `docs/CATALOG_DISTRIBUTION_TRUST.md` in the Starmap repository gives the steps that verify the bundle.
3. Move the catalog payload file across the boundary, and copy it to the chosen path on each gateway host.
4. Set the catalog settings. These settings have deployment scope. Under shared management, write them as the next shared revision with `starport config apply`. Refer to [Change shared catalog settings](../configure/precedence.md#change-shared-catalog-settings). Under local management, set them on each gateway.

   ```dotenv
   STARPORT_CATALOG_SOURCE=file
   STARPORT_CATALOG_SOURCE_URL=/var/lib/starport/catalog/catalog.json
   STARPORT_CATALOG_ACQUISITION_ENABLED=false
   STARPORT_CATALOG_ACQUISITION_SOURCES=
   STARPORT_CATALOG_SOURCE_MAX_AGE=24h
   ```

   `STARPORT_CATALOG_ACQUISITION_ENABLED=false` stops scheduled provider observations. The explicit empty `STARPORT_CATALOG_ACQUISITION_SOURCES=` also stops the provider observations of an explicit refresh.

5. Restart each gateway. Then read the status of each gateway:

   ```bash
   rm -f status.json
   curl --fail-with-body -sS -o status.json -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
     "$STARPORT_URL/api/v1/admin/catalog/status" &&
     jq '{source: .runtime.source_kind, fallback: .runtime.fallback, lease: .runtime.lease, catalog: .freshness.catalog, state: .route_validation.state}' status.json &&
     jq -e '.runtime.source_kind == "file" and .route_validation.state == "accepted" and
       (.runtime.fallback == false or (.runtime.lease | IN("lease_held", "lease_not_required") | not))' status.json
   ```

**Expected result:** Each gateway prints `true` on the last line. On the gateway that reads the source, with `runtime.lease` as `lease_held` or `lease_not_required`, `runtime.fallback` must be `false`: the runtime has a generation from the file. In a fleet, another replica can show `"fallback": true` while it serves the fleet catalog. No gateway sends a catalog request out of the network.

**Verification:** Do this check after each later transfer. It proves that the gateway routes on the new file.

1. Choose a model that the new file adds, and set `EXPECTED_MODEL` to its ID. Get a gateway API key with the `models:read` scope in `$STARPORT_API_KEY`, from an account that the model access policy lets read that model. The [discovery route](../catalog-lifecycle/discovery.md) lists the models of the accepted head.
2. Use the gateway whose `runtime.lease` is `lease_held`, or `lease_not_required` on a single gateway. Only that gateway reads the source in a fleet. Record its accepted generation ID before you copy the new file. Record it after the settings of step 4, because a change to the acquisition settings also changes the ID.

   ```bash
   PRIOR_ID=$(curl --fail-with-body -sS -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
     "$STARPORT_URL/api/v1/admin/catalog/status" | jq -er '.route_validation.accepted.generation_id | select(length > 0)') &&
     echo "prior: $PRIOR_ID"
   ```

3. Copy the new file to the chosen path on each gateway host.
4. On the same gateway, start a [refresh run](../operate-starport/catalog-updates.md#refresh-the-catalog-and-read-the-run), or wait one `STARPORT_CATALOG_SOURCE_POLL_INTERVAL`.
5. Read the status and the discovery list of the same gateway:

   ```bash
   EXPECTED_MODEL="<model-that-the-new-file-adds>"
   rm -f status.json discovery.json
   curl --fail-with-body -sS -o status.json -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
     "$STARPORT_URL/api/v1/admin/catalog/status" &&
     jq -e --arg prior "$PRIOR_ID" '.route_validation.state == "accepted" and (.route_validation.accepted.generation_id // "") != "" and .route_validation.accepted.generation_id != $prior' status.json &&
     curl --fail-with-body -sS -o discovery.json -H "Authorization: Bearer $STARPORT_API_KEY" \
       "$STARPORT_URL/api/v1/catalog/discovery" &&
     jq -e --arg model "$EXPECTED_MODEL" 'any(.models[]; .id == $model)' discovery.json
   ```

   The block prints `true` twice. If the first check prints `false`, the gateway did not accept a new generation: wait one poll interval, and run the block again. A `rejected` state means that Starport refused the generation. With the provider observations off, a new ID comes from the file, but only the model check proves the content of the file. If the new file adds no model, choose a fact that the [discovery route](../catalog-lifecycle/discovery.md) shows and that the transfer changes, for example a new offering of a model.

**If it fails:** A `file` source with no path stops the start. A file larger than 64 MiB or a file that does not decode leaves the accepted head unchanged. Read [Catalog failures](../troubleshoot/catalog-failures.md).

**Related settings:**

- `STARPORT_CATALOG_SOURCE_POLL_INTERVAL` sets how often the runtime reads the file again.
- `STARPORT_CATALOG_GENERATION_PIN` stops catalog changes on one retained generation.
- Refer to [Sources and the baseline](../catalog-lifecycle/sources-and-baseline.md).
