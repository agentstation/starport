---
title: Observations, authority, and acceptance
area: catalog-lifecycle
order: 2
summary: Understand how provider observations, an authority, and route validation decide which catalog generation becomes the accepted head.
---

A catalog generation becomes the accepted head only after Starport validates it. This topic explains observations, authority, and acceptance.

## Provider observations

An observation is a read of a provider model list by the Starmap runtime of this instance. Starmap reconciles the observations with the authored model definitions and makes a new generation. Starport then validates that generation before it routes on it.

| Setting | Default | Effect |
| --- | --- | --- |
| `STARPORT_CATALOG_ACQUISITION_ENABLED` | `true` | `false` stops scheduled observations only. An explicit refresh still runs each permitted acquisition input. |
| `STARPORT_CATALOG_ACQUISITION_INTERVAL` | `4h` | `0s` makes one observation at start and no repeat. |
| `STARPORT_CATALOG_ACQUISITION_SOURCES` | not set | Selects the permitted inputs: `providers`, `local_catalog`, `models_dev_http`, `models_dev_git`. When you do not set it, the host defaults apply. An explicit empty value turns off each acquisition input. |

To prevent each provider observation, also for an explicit refresh, set `STARPORT_CATALOG_ACQUISITION_SOURCES=` with an empty value. `STARPORT_CATALOG_ACQUISITION_ENABLED=false` alone does not prevent an observation during an explicit refresh.

An observation uses a catalog acquisition credential. Starport checks `STARPORT_CATALOG_<PROVIDER>_<FIELD>` first, then `STARMAP_<PROVIDER>_<FIELD>`, then `STARPORT_<PROVIDER>_<FIELD>`, then the names that the catalog declares. Account BYOK records do not supply acquisition credentials.

## Authority

The `require_authority` startup policy binds catalog permission to one Starmap authority and one policy.

- `STARPORT_CATALOG_SOURCE` must be `starmap`.
- `STARPORT_CATALOG_ACQUISITION_ENABLED` must be `false`.
- `STARPORT_CATALOG_SOURCE_AUTHORITY_ID` and `STARPORT_CATALOG_SOURCE_POLICY_ID` must match the upstream authority.

The embedded baseline can supply diagnostics at a cold start. It cannot give inference permission. If the authority stops, the gateway keeps its accepted generation, but it refuses new requests after the authority permission expires. A new request, a retry, a queued batch line, and a cache delivery each need current permission. A stream that started before a withdrawal can finish.

## Acceptance

Starport keeps two pointers to the generation records.

| Pointer | Meaning |
| --- | --- |
| Newest generation (`route_validation.candidate`) | The newest generation that the runtime published. It can be the accepted head, a rejected generation, or a generation that waits for validation. |
| Accepted head (`route_validation.accepted`) | The newest generation that passed the route, connector, and credential checks of Starport. Starport routes on this generation. |

A rejected generation leaves the accepted head unchanged. The routes, the connectors, and the response cache identity then stay the same. `route_validation.state` in the admin catalog status is `unknown`, `pending`, `accepted`, or `rejected`.

To hold the gateway on one retained generation, refer to [The generation pin](../operate-starport/catalog-updates.md#the-generation-pin).

## Runtime generation limit

The process holds at most four current, retained, or prepared generations. An update that reaches this limit stops with the reason `runtime_generation_capacity`. Retained requests can finish. Retry the update after a retained request releases its generation. For the provider and model counts that the status routes report, refer to [Membership and routability](routability.md#counts).

## Read the acceptance state

**Audience:** An operator who must know which generation a gateway routes on.

**Before you start:**

- Set `$STARPORT_URL` to the gateway address, for example `http://127.0.0.1:7827`.
- Get an [admin gateway API key](../start/keys-and-roles.md#use-an-admin-gateway-api-key) in `$STARPORT_ADMIN_KEY`.
- Install `jq`.

**Steps:**

1. Read the admin catalog status.

   ```bash
   rm -f status.json
   curl --fail-with-body -sS -o status.json -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
     "$STARPORT_URL/api/v1/admin/catalog/status" &&
     jq '.route_validation | {state, head: .accepted.generation_id, newest: .candidate.generation_id, reason: .rejected.reason}' status.json &&
     jq -e '.route_validation.state == "accepted" and (.route_validation.accepted.generation_id // "") != ""' status.json ||
     echo "FAIL: the newest generation is not the accepted head"
   ```

2. Read `head` for the accepted head.
3. Read `newest` for the newest generation.
4. If `state` is `"rejected"`, read `reason`.

**Expected result:** `state` is `"accepted"`, `head` and `newest` name the same generation, and the last line is `true`. This check proves only that the newest generation routes. It does not prove what the generation contains. To prove that a source change reached the gateway, check a model or an offering that the change adds. Refer to the verification in [Set up an air-gapped mirror](../operate-starmap/imports-and-mirrors.md#set-up-an-air-gapped-mirror).

**If it fails:** Read [Catalog failures](../troubleshoot/catalog-failures.md#rejected-generation). Starport keeps the last accepted head while you correct the cause.

**Related settings:**

- `STARPORT_CATALOG_SOURCE_STARTUP_POLICY` selects the authority policy.
- `STARPORT_CATALOG_REFRESH_TIMEOUT` caps one refresh run. The default `0s` adds no cap.
- Refer to [Catalog updates](../operate-starport/catalog-updates.md).
