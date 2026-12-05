---
title: Sources and the baseline
area: catalog-lifecycle
order: 1
summary: Select a catalog source, understand the embedded baseline and the publication channel, and read the freshness grades.
---

Each Starport process reads one connected Starmap runtime, and that runtime reads one selected source. This topic explains the source kinds, the embedded baseline, the publication channel, and freshness.

## Source kinds

`STARPORT_CATALOG_SOURCE` selects the source. The default is `public`. A private source never falls back to the public channel.

| Source | Reads | Needs |
| --- | --- | --- |
| `public` | Signed releases of the public Starmap repository | Network access to GitHub |
| `github` | Signed releases of a GitHub repository that you name | `STARPORT_CATALOG_SOURCE_REPOSITORY`, and `STARPORT_CATALOG_SOURCE_TOKEN` for a private repository |
| `starmap` | A central Starmap server | `STARPORT_CATALOG_SOURCE_URL` and `STARPORT_CATALOG_SOURCE_API_KEY` |
| `file` | One catalog file on local disk | An absolute `STARPORT_CATALOG_SOURCE_URL` |
| `embedded` | The baseline in the binary | Nothing |

The source API key and the source token are catalog credentials. They do not pay a provider. Configuration inspection redacts both values and the source URL.

## The embedded baseline

Each Starport binary contains an embedded catalog baseline. The startup policy decides when the gateway uses it.

| `STARPORT_CATALOG_SOURCE_STARTUP_POLICY` | Start behavior |
| --- | --- |
| `prefer_source` | Start on the baseline. Use the source after the first successful read. This is the default. |
| `require_source` | Read the source once at start. Stop the start if that read fails. |
| `require_authority` | Keep diagnostics. Refuse new inference until the configured authority permits it. |
| `prefer_local` | Start from the retained catalog or the baseline. |

`runtime.fallback` in the admin catalog status is `true` while the runtime has no generation from its upstream source, for example before the first successful read. With the `embedded` source, the embedded catalog is the selected source, and the flag is `false`. The flag does not name the generation that routes. `route_validation.accepted.generation_id` names it. The accepted head is the newest generation that Starport validated and routes on. A restart starts from it. A gateway that cannot reach its source still routes on its last accepted head. With the `require_authority` startup policy, the gateway keeps that head but refuses new requests after the authority permission expires. Refer to [Authority](observations-and-authority.md#authority).

## The publication channel

The `public` and `github` sources read one attested channel. `STARPORT_CATALOG_SOURCE_CHANNEL` names it. Read the current default with `starport config effective --json`.

`STARPORT_CATALOG_SOURCE_POLL_INTERVAL` sets the check period. The default is `1h`. `STARPORT_CATALOG_SOURCE_MAX_HOPS` limits the publication chain of a `starmap` source. The default is `8`.

## Freshness

Freshness grades three ages. The grades are `current`, `warn`, `critical`, and `unknown`.

| Field | Age that it grades |
| --- | --- |
| `freshness.catalog` | The generation that the Starmap runtime holds. If Starport refused that generation (`route_validation.state` is `rejected`), it is newer than the accepted head that routes. |
| `freshness.channel` | The origin publication, through each hop |
| `freshness.source_check` | The last check of the source by this instance |

`STARPORT_CATALOG_SOURCE_MAX_AGE` sets the freshness threshold. The default is `6h`. A `freshness.catalog` or `freshness.channel` age at or above the threshold grades as `warn`. Starmap derives the `critical` threshold from it at five thirds of the value, so the default `6h` gives `10h`. The setting does not refuse a generation. Each polling hop adds one poll interval to the channel age. A local provider observation does not reset the channel age.

## Select a source

**Audience:** An operator who selects where a gateway gets its catalog.

**Before you start:**

- Decide on a topology. Refer to [Catalog source topologies](../architecture/topologies.md).
- For a `starmap` source, get the server URL and a source API key.
- Set `$STARPORT_URL` to the gateway address, for example `http://127.0.0.1:7827`.
- Get an [admin gateway API key](../start/keys-and-roles.md#use-an-admin-gateway-api-key) in `$STARPORT_ADMIN_KEY`.

**Steps:**

1. Set `STARPORT_CATALOG_SOURCE` to the source kind.
2. Set the URL, repository, or credential that the table names.
3. Set `STARPORT_CATALOG_SOURCE_STARTUP_POLICY` if `prefer_source` is not correct.
4. Validate the configuration.

   ```bash
   starport config validate --json
   ```

5. Under shared management, write the values as the next shared revision with `starport config apply`. The command writes the complete local catalog configuration, not only the changed values. Refer to [Change shared catalog settings](../configure/precedence.md#change-shared-catalog-settings) before you run it.
6. Restart the gateway. In a fleet, restart each replica.
7. Read the source kind, the source health, and the lease state.

   ```bash
   curl --fail-with-body -sS -o status.json -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
     "$STARPORT_URL/api/v1/admin/catalog/status" \
     && jq '.runtime.source_kind, .source_health, .runtime.lease' status.json
   ```

**Expected result:** The first line is the selected kind. For a `public`, `github`, `starmap`, or `file` source, `source_health` is `ok` after the first successful source read since the start. A start sets it to `unknown`, and a failed read sets it to `unavailable`. In a fleet, only the replica with `lease_held` reads the source. Read that replica. Check the other replicas with `/health/ready` and the accepted generation. If `source_health` stays `unknown`, start a [refresh run](../operate-starport/catalog-updates.md#refresh-the-catalog-and-read-the-run) on that gateway, and read it again. For a `starmap` source on one gateway, the last command prints this:

```text
"starmap"
"ok"
"lease_not_required"
```

For the `embedded` source, the gateway reads no source. `source_health` is `ok`, and `runtime.fallback` is `false`, because the embedded catalog is the selected source.

**If it fails:** An unknown source kind stops the start. A `starmap` or `file` source with no URL stops the start. For a stale source, read [Catalog failures](../troubleshoot/catalog-failures.md).

**Related settings:**

- `STARPORT_CATALOG_STARTUP_SPREAD` spreads the first source read of a fleet. The default is `15m`.
- `STARPORT_CATALOG_TRANSFER_IDLE_TIMEOUT` ends a transfer that stops. The default is `2m`.
- `STARPORT_CATALOG_TRANSFER_MAX_DURATION` limits one transfer. The default is `1h`.
