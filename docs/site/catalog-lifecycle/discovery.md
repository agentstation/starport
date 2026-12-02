---
title: Model discovery and readiness
area: catalog-lifecycle
order: 4
summary: Read the permitted catalog facts for a caller, and understand why discovery readiness is always unknown.
---

Discovery shows a caller the catalog facts that its key and account permit. This topic explains what the discovery route returns, what it does not assert, and how it differs from the model lists. This page owns the complete list of the reasons that remove a model from the model lists.

## The discovery route

`GET /api/v1/catalog/discovery` needs a gateway API key with the `models:read` scope or the `*` scope. The `admin` scope alone does not give access to this route. The route reads one accepted generation and the current key and account policy. It does not call a provider or a secret manager.

| Field | Meaning |
| --- | --- |
| `generation_id` | The accepted generation that supplied the facts |
| `models[].id`, `name`, `description` | One permitted model definition |
| `offerings[].provider`, `provider_model_id` | One permitted provider offering of the model |
| `offerings[].availability`, `lifecycle` | Catalog facts of the offering |
| `offerings[].operations` | The operations that the catalog declares |
| `offerings[].routable_operations` | The operations that route planning can reach in this build |
| `offerings[].readiness` | Always `unknown` |

A model definition is a model that the catalog names, such as one model family release. An offering is one provider that serves that model under its own provider model ID.

## Readiness is always unknown

The `readiness` field of each offering is always `unknown`. Discovery does not read provider credentials, so it cannot tell a caller that a request will succeed. A missing provider credential does not remove a permitted entry.

`routable_operations` shows structural support only. It does not grant permission, and it does not show a usable credential. An empty list means that route planning excluded the offering. Refer to [Membership and routability](routability.md).

## Discovery compared with the model lists

The model lists at `GET /v1/models` and `GET /api/v1/models` use a different membership rule. Discovery shows each permitted model, also when no route reaches it. The model lists show only the permitted models that have at least one route.

### Why a model is not in the model lists

A model is in the model lists only when at least one of its offerings passes all of these filters. Starport applies the caller filters first. Then route planning gives each offering the first exclusion that applies, in the order of the table.

| Filter | Removes an offering when | Kind |
| --- | --- | --- |
| Account model access | The account has a model access list, and the list does not include the provider and the provider model ID | Caller permission |
| Key model access | The gateway API key has a model list, and the list includes neither the model definition ID nor `provider/provider_model_id` | Caller permission |
| `adapter_not_ready` | No compiled adapter can send a request to the provider | Route planning |
| `catalog_retired` | The catalog marks the offering lifecycle as retired | Catalog fact |
| `catalog_unavailable` | The catalog marks the offering as unavailable | Catalog fact |
| `offering_unavailable` | The gateway availability state withholds the offering now | Runtime state |
| `operation_unsupported` | The offering and the adapter have no shared operation with a usable endpoint | Route planning |
| `operation_unpriced` | Each shared operation has no catalog price, so the gateway cannot bill it | Route planning |

The caller filters also apply to discovery. The other filters apply only to the model lists. A provider credential is not a filter. A model with a route and no provider credential stays in the model lists, and a request to it fails at execution. Refer to [Membership and routability](routability.md) for the correction of each exclusion.

| Question | Use |
| --- | --- |
| Which models can this key read in the catalog? | `GET /api/v1/catalog/discovery` |
| Which models have a route for this key? | `GET /v1/models` or `GET /api/v1/models` |
| Can a request to this model succeed now? | Send the request, or read the provider status as an admin |

## Freshness and caches

Discovery and the model lists send `Cache-Control: no-store`. Do not keep a copy of a response in a shared cache. Starport reads the caller policy again before it sends the response. If the policy changes, an identity record is not readable, or the catalog authority withdraws permission, the route returns `503` with `Retry-After: 30` and no catalog facts.

## Canonical reconciliation

The Starmap module `github.com/agentstation/starmap` reconciles provider observations into one canonical catalog. This is the canonical reconciliation that Starport depends on. Starport uses the Starmap module that this release pins. The `starmap_module_version` field of the site manifest at `/docs/manifest.json` shows that version.

## Read the discovery facts for a key

**Audience:** A developer who must find which models a gateway API key can read.

**Before you start:**

- Set `$STARPORT_URL` to the gateway address, for example `http://127.0.0.1:7827`.
- Get a gateway API key with the `models:read` scope in `$STARPORT_API_KEY`.
- Install `jq`.

**Steps:**

1. Send a request to the discovery route.

   ```bash
   set -o pipefail
   curl --fail-with-body -sS -H "Authorization: Bearer $STARPORT_API_KEY" "$STARPORT_URL/api/v1/catalog/discovery" \
     | jq '[.models[].offerings[].readiness] | unique'
   ```

2. Read `generation_id`.

   ```bash
   set -o pipefail
   curl --fail-with-body -sS -H "Authorization: Bearer $STARPORT_API_KEY" "$STARPORT_URL/api/v1/catalog/discovery" \
     | jq -er '.generation_id'
   ```

3. For each offering, compare `operations` with `routable_operations`.

**Expected result:** The response lists each permitted model. The first command prints this:

```json
["unknown"]
```

If the key can read no model, the first command prints `[]`.

**If it fails:**

| Response | Cause | Correction |
| --- | --- | --- |
| `401` with `Invalid API key` | The gateway does not know the key | Use a valid gateway API key |
| `403` | The key does not have the `models:read` scope or the `*` scope, or the account or the key is denied | Create a key with the `models:read` scope, or correct the account access |
| `503` with `Retry-After: 1` and `Authorization is temporarily unavailable` | The gateway cannot read its identity records | Send the request again after the delay |
| `503` with `Retry-After: 30` and `The catalog is not available.` | The gateway has no usable catalog, the caller policy changed during the request, or the catalog authority withdrew permission | Read [Catalog failures](../troubleshoot/catalog-failures.md) |

**Related settings:** Refer to [Keys and roles](../start/keys-and-roles.md) for the `models:read` scope.
