---
title: Catalog updates
area: operate-starport
order: 5
summary: Control when a gateway reads its catalog source and observes providers, start a refresh, pin a generation, promote a fleet baseline, and alert on freshness.
---

A gateway changes its catalog in two ways. It reads new publications from its source, and it observes providers directly. Each way has its own controls. A new generation routes only after Starport accepts it. Refer to [Observations, authority, and acceptance](../catalog-lifecycle/observations-and-authority.md) for the acceptance rules.

Each `curl` command on this page needs an admin gateway API key in `$STARPORT_ADMIN_KEY`. Refer to [Keys and roles](../start/keys-and-roles.md#use-an-admin-gateway-api-key). `$STARPORT_URL` is the gateway address, for example `http://127.0.0.1:7827`.

## Update controls

| Setting | Default | Effect |
| --- | --- | --- |
| `STARPORT_CATALOG_SOURCE_REFRESH_MODE` | `automatic` | `manual` permits only explicit source reads. |
| `STARPORT_CATALOG_SOURCE_POLL_INTERVAL` | `1h` | The period of the source check |
| `STARPORT_CATALOG_ACQUISITION_ENABLED` | `true` | `false` stops scheduled provider observations. |
| `STARPORT_CATALOG_ACQUISITION_SOURCES` | Not set | Limits the acquisition sources that a provider observation can use |
| `STARPORT_CATALOG_ACQUISITION_INTERVAL` | `4h` | The period of provider observations. `0s` makes one observation at start. |
| `STARPORT_CATALOG_STARTUP_SPREAD` | `15m` | Spreads the first source read across a fleet |
| `STARPORT_CATALOG_REFRESH_TIMEOUT` | `0s` | An added limit on one refresh run. `0s` adds no limit. |
| `STARPORT_CATALOG_SOURCE_MAX_AGE` | `6h` | The freshness threshold of the source. Starport grades an older source as degraded. |
| `STARPORT_CATALOG_GENERATION_PIN` | Not set | Holds the catalog on one retained generation |

Each catalog setting on this page has deployment scope. Under shared management, change it as in [Change shared catalog settings](../configure/precedence.md#change-shared-catalog-settings). `starport config effective` shows each value with its authority and origin. The command prints the shared Starmap names, for example `STARMAP_CATALOG_SOURCE_POLL_INTERVAL`. Starport reads the `STARPORT_CATALOG_` names first. For a deployment-scope setting, it also reads the `STARMAP_CATALOG_` name as a fallback.

The acquisition switch and the source refresh mode are independent. With `ACQUISITION_ENABLED=false`, the gateway still reads new source publications. To stop automatic changes from the source too, set `SOURCE_REFRESH_MODE=manual`.

Startup refuses a removed setting and names its replacement. For example, `STARPORT_CATALOG_REFRESH_INTERVAL` became `STARPORT_CATALOG_ACQUISITION_INTERVAL`.

## Update policy selector

The update policy decides when the catalog of a gateway can change. It is independent from the catalog source topology. First select the topology in [Catalog source topologies](../architecture/topologies.md). Then select one policy from this table.

| Policy | Settings | Catalog changes |
| --- | --- | --- |
| Automatic | The defaults | Source reads each hour and provider observations each 4 hours |
| Source only | `STARPORT_CATALOG_ACQUISITION_ENABLED=false` | Source reads. Scheduled provider observations stop, but an explicit refresh run still observes providers. To prevent provider observations, also limit `STARPORT_CATALOG_ACQUISITION_SOURCES`. |
| Manual | `STARPORT_CATALOG_SOURCE_REFRESH_MODE=manual` and `STARPORT_CATALOG_ACQUISITION_ENABLED=false` | Only an explicit refresh run |
| Pinned | `STARPORT_CATALOG_GENERATION_PIN="<generation-id>"` | None until the pin changes |
| Offline | `STARPORT_CATALOG_NETWORK_MODE=offline` | No change from a catalog network request |

Each architecture target has a usual policy:

| Target | Usual policy |
| --- | --- |
| [T1](../architecture/recipes.md#t1-standalone-starmap) | Starmap controls its own updates. Refer to [Run a central Starmap server](../operate-starmap/central-server.md). |
| [T2](../architecture/recipes.md#t2-persistent-local-starport) | Automatic |
| [T3](../architecture/recipes.md#t3-one-production-server) | Automatic. Use the pin for a controlled change window. |
| [T4](../architecture/recipes.md#t4-replicated-starport) | Automatic. The replica that holds the refresh lease runs the source reads and the observations. |
| [T5](../architecture/recipes.md#t5-internal-starmap-server) | Automatic, or source only when the server owns the provider observations |
| [T6](../architecture/recipes.md#t6-restricted-or-air-gapped-installation) | Source only with the `file` source |
| [T7](../architecture/recipes.md#t7-ephemeral-development) | The development defaults |

## The generation pin

`STARPORT_CATALOG_GENERATION_PIN` names one retained generation. While the setting has a value, acceptance refuses each new generation that differs from the pinned generation. The pin stays until the configuration changes. The console does not pin a generation. It points to the pin field in Settings.

## The refresh run

`POST /api/v1/admin/catalog/refresh` starts one run and returns `202` with a `Location` header. A second request while a run is active joins that run, and the response shows `"joined": true`. The run states are `accepted`, `running`, `succeeded`, `failed`, and `canceled`. `DELETE /api/v1/admin/catalog/refreshes/{run_id}` cancels a run.

## Freshness alerts

`GET /api/v1/admin/catalog/status` grades three ages. Each grade is `current`, `warn`, `critical`, or `unknown`. The gateway computes the grade, so an alert reads the grade and does not compute an age. The Prometheus scrape has no catalog metric, so use a JSON probe.

| Alert | Condition | Action |
| --- | --- | --- |
| Catalog stale | `freshness.catalog` is `warn` for 30 minutes | Find the late source or the slow hop. |
| Catalog critical | `freshness.catalog` is `critical` | Page an operator. |
| Channel stale | `freshness.channel` is `warn` or worse for 30 minutes | Examine the upstream publication chain. |
| Source check stale | `freshness.source_check` is `critical` | Examine the network path to the source. |
| Fallback active | `runtime.fallback` is `true` 15 minutes after the `STARPORT_CATALOG_STARTUP_SPREAD` period, on a single gateway with scheduled source reads: a source other than `embedded`, no generation pin, the `automatic` source refresh mode, and one of these: the `starmap` source in the `configured` network mode, a `file` source with a `STARPORT_CATALOG_SOURCE_POLL_INTERVAL` above `0s` in either network mode, or another source with an interval above `0s` in the `configured` network mode | Restore the source. |
| Gateway not ready | `GET /health/ready` returns `503`, or `route_validation.accepted.generation_id` has no value | Read [Catalog failures](../troubleshoot/catalog-failures.md). |
| New generation refused | `route_validation.state` is `rejected` | Read [Catalog failures](../troubleshoot/catalog-failures.md). |

A `critical` grade with `runtime.fallback` as `false` means that the accepted head still routes. With `runtime.fallback` as `true`, the runtime has no generation from its source. `runtime.fallback_reason` gives the cause: `awaiting_source` or `source_unavailable`. With the `embedded` source, `runtime.fallback` is `false`, because the embedded catalog is the selected source. In a fleet, only the replica that holds the catalog lease reads the source, so another replica can show `true` while it serves the fleet catalog. For a fleet, use the readiness alert on each replica.

One exception applies to the startup policy `require_authority`, which you set with `STARPORT_CATALOG_SOURCE_STARTUP_POLICY`. With this policy, the gateway keeps its accepted catalog, but it refuses each new attempt after the authority permission expires. The refusal says `Catalog permission is unavailable.` A stream that started before the expiry continues to its end.

## Refresh the catalog and read the run

**Audience:** An operator who wants a new catalog now and does not want to wait for the next interval.

**Before you start:**

- Get an admin gateway API key in `$STARPORT_ADMIN_KEY`.
- Make sure that `STARPORT_CATALOG_GENERATION_PIN` has no value.

**Steps:**

1. Start a refresh run and keep its `id`.
2. Read the run until its state is `succeeded`, `failed`, or `canceled`. The loop reads the run up to 60 times, with 5 seconds between reads.

```bash
set -o pipefail
if RUN_ID=$(curl --fail-with-body -sS -X POST -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
  "$STARPORT_URL/api/v1/admin/catalog/refresh" | jq -er '.id'); then
  echo "run: $RUN_ID"
  rm -f run.json
  for attempt in $(seq 1 60); do
    curl --fail-with-body -sS -o run.json -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
      "$STARPORT_URL/api/v1/admin/catalog/refreshes/$RUN_ID" \
      && jq -e '.state | IN("succeeded", "failed", "canceled")' run.json > /dev/null && break
    sleep 5
  done
  jq '{state, changed, generation_id, reason}' run.json && jq -e '.state == "succeeded"' run.json
else
  echo "FAIL: the refresh run did not start"
  false
fi
```

**Expected result:** The block prints `run:` and the run ID. The run state is `succeeded`, and the last line is `true`. `changed` is `true` when the run produced a new generation.

**Verification:**

```bash
rm -f status.json
curl --fail-with-body -sS -o status.json -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
  "$STARPORT_URL/api/v1/admin/catalog/status" &&
  jq '{catalog: .freshness.catalog, validation: .route_validation.state, accepted: .route_validation.accepted.generation_id}' status.json &&
  jq -e '.route_validation.state != "rejected" and (.route_validation.accepted.generation_id // "") != ""' status.json
```

The last line is `true`: Starport did not refuse the newest generation, and it has an accepted head. The catalog grade grades the generation that the Starmap runtime holds. The grade is `current` when that generation is younger than `STARPORT_CATALOG_SOURCE_MAX_AGE`. A successful run can keep an older generation, so the grade can be `warn` or `critical`. A refused generation can show `current` while the older accepted head routes, so read the grade only with the validation state.

**If it fails:** A `failed` run has a `reason` field. The accepted head continues to route, except under `require_authority` after the authority permission expires. Read [Catalog failures](../troubleshoot/catalog-failures.md).

**Related settings:**

- `STARPORT_CATALOG_NETWORK_MODE=offline` stops catalog network requests.
- Refer to [Sources and the baseline](../catalog-lifecycle/sources-and-baseline.md).

## Promote the fleet baseline

A fleet keeps its retained catalog baseline when you deploy a new binary. To make the packaged baseline of the new binary the retained fleet baseline, promote it. Promotion is for a fleet only. It needs Valkey and PostgreSQL storage. A local deployment refuses both commands, because it serves the baseline of its binary.

The command records a request in shared storage. The gateway that holds the publication lease executes the request at its next lease renewal. The command does not take the lease, does not start a gateway, and does not stop the gateways that run.

**Audience:** An operator who upgrades a fleet and wants the new packaged catalog as its retained baseline.

**Before you start:**

- Complete the upgrade of every gateway to the new binary. Follow [Shared deployments of earlier releases](../storage/migration.md#shared-deployments-of-earlier-releases). Do not start a promotion before the upgrade is complete. The fleet keeps its retained baseline during the upgrade.
- Make sure that a gateway of the new binary holds the publication lease. The lease holder promotes only the packaged generation of its own binary.
- Use a host that has the fleet configuration, including its catalog settings, and the new binary.

**Steps:**

1. Compare the packaged baseline with the retained baseline. The command reads shared storage and writes nothing.
2. If `promotable` is `true`, promote with the `head_revision` from the status. The operation ID is your stable name for this promotion: 1 to 128 letters, digits, `.`, `_`, `:`, or `-`.

```bash
STATUS=$(starport catalog baseline-status --json)
jq '{packaged, retained, head_revision, promotable, refusal}' <<<"$STATUS"
HEAD_REVISION=$(jq -r '.head_revision' <<<"$STATUS")

RECEIPT=$(starport catalog promote-baseline \
  --operation-id "promote-2026-12-01" \
  --expected-revision "$HEAD_REVISION" \
  --json)
PROMOTE_EXIT=$?
echo "exit status: $PROMOTE_EXIT"
jq '{status, previous, promoted, refusal}' <<<"$RECEIPT"
```

**Expected result:** The command prints `exit status: 0`. The receipt shows `"status": "applied"`. `promoted.generation_id` is the `packaged` generation from the status. `previous` names the retained baseline before the promotion: its `generation_id`, its `checksum`, and the fleet head `revision` before the promotion.

**Verification:**

```bash
starport catalog baseline-status --json |
  jq -e '(.packaged.generation_id // "") != "" and .retained == .packaged' ||
  echo "FAIL: the retained baseline is not the packaged baseline"
```

The command prints `true`. The `retained` baseline has the same generation ID and the same checksum as the `packaged` baseline. The checksum match proves the content, not only the ID.

**If it fails:**

- `promotable` is `false`: read `refusal`. Before the first gateway starts, the fleet has no head. Start a gateway to publish the first fleet head.
- The status refuses to report the retained baseline: run the command with the catalog configuration of the fleet.
- The receipt shows `"status": "refused"`, and the command exits with a non-zero status: read `refusal`.
- The wait ends before an outcome, and the command exits with status `1`: run the command again with the same operation ID. A request stays recorded for 10 minutes. `--wait` sets the maximum wait. The default is 3 minutes.
- The command says that no gateway leads the fleet: start a gateway with the new binary. It executes the recorded request.
- A request with a different operation ID is pending: the refusal names it. Wait for it, or continue it with its operation ID.

**Related settings:**

- Refer to [Sources and the baseline](../catalog-lifecycle/sources-and-baseline.md).
