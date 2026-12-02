---
title: Membership and routability
area: catalog-lifecycle
order: 3
summary: Find why a model in the accepted catalog does not route, and read the counts that each route reports.
---

A model can be in the accepted catalog generation and still have no route. This topic explains how route planning selects the offerings that a request can reach.

## Membership compared with a route

Catalog membership means that the accepted generation contains the model definition and its provider offerings. A route means that the gateway has a compiled adapter for the provider and that the offering passes each planning check. A callable provider offering also needs a usable provider inference credential at the time of the request.

Route planning gives each offering in the generation one verdict. An offering that planning excludes carries the first exclusion that applies, in this order.

| Exclusion | Cause | Correction |
| --- | --- | --- |
| `adapter_not_ready` | This build has no adapter that can carry a request to the provider. | Use a build with an adapter for the provider. |
| `catalog_retired` | The offering lifecycle is retired. | Select another offering. |
| `catalog_unavailable` | The catalog declares the offering unavailable. | Wait for a new generation, or select another offering. |
| `offering_unavailable` | The gateway availability state withholds the offering now. This is runtime state, not a catalog fact. | Read `offerings[].state` and `offerings[].reason` in the provider status. |
| `operation_unsupported` | The offering and the adapter share no operation with a usable endpoint. | Use a build that supports the operation. |
| `operation_unpriced` | Each shared operation has no catalog price, so the gateway cannot bill it. | Add a price in the Starmap catalog. |

## Adapter readiness and credential readiness

Adapter readiness and credential readiness are different facts. Adapter readiness means only that a compiled adapter for the provider exists. It does not read a credential. A provider with a ready adapter and no credential has routes. A request to one of those routes then fails with `Provider credentials are unavailable.`

The provider status at `GET /api/v1/admin/providers` shows both facts for each provider.

| Field | Values |
| --- | --- |
| `adapter.state` | `ready`, `unsupported_transport`, `unsupported_authentication`, `no_offerings` |
| `operator_credential.state` | `ready`, `not_configured`, `denied`, `invalid`, `unavailable`, `refreshing` |
| `offerings[].routing.state` | `unknown`, `routable`, `unroutable` |
| `offerings[].routing.reason` | The exclusion from the table above. The field is absent for `operation_unpriced`. |

## Counts

| Count | Route | Meaning |
| --- | --- | --- |
| `catalog.providers` | `GET /api/v1/admin/catalog/status` | Providers in the accepted generation |
| `catalog.models` | `GET /api/v1/admin/catalog/status` | Routable models in the accepted generation |
| `providers` | `GET /api/v1/catalog` | Permitted providers with accepted offerings |
| `models` | `GET /api/v1/catalog` | Permitted routable model definitions |

The output of `starport doctor` also gives the number of provider adapters and routable offerings in this build.

## Remove a model from the routes of one deployment

Starport has no removal targets. A removal target is a store, route, command, or console screen that deletes a catalog record. Starmap owns the rename and restore behavior of catalog records. To remove a model from the routes of one deployment, change the account model access or the key model access. To remove it from each deployment, change the Starmap catalog.

## Find why a model does not route

**Audience:** An operator who finds a model in the catalog and cannot send a request to it.

**Before you start:**

- Set `$STARPORT_URL` to the gateway address, for example `http://127.0.0.1:7827`.
- Get an [admin gateway API key](../start/keys-and-roles.md#use-an-admin-gateway-api-key) in `$STARPORT_ADMIN_KEY`.
- Set `$PROVIDER` to the provider ID and `$PROVIDER_MODEL` to the provider model ID of the offering.
- Install `jq`.

**Steps:**

1. Read the routing verdict of the offering.

   ```bash
   set -o pipefail
   curl --fail-with-body -sS -H "Authorization: Bearer $STARPORT_ADMIN_KEY" "$STARPORT_URL/api/v1/admin/providers" \
     | jq --arg p "$PROVIDER" --arg m "$PROVIDER_MODEL" \
       '.providers[] | select(.provider_id == $p) | .offerings[] | select(.provider_model_id == $m) | .routing'
   ```

2. Read `adapter.state` and `operator_credential.state` of the provider.

   ```bash
   set -o pipefail
   curl --fail-with-body -sS -H "Authorization: Bearer $STARPORT_ADMIN_KEY" "$STARPORT_URL/api/v1/admin/providers" \
     | jq --arg p "$PROVIDER" '.providers[] | select(.provider_id == $p) | {adapter: .adapter.state, credential: .operator_credential.state}'
   ```

3. Apply the correction for the exclusion or the credential state.

**Expected result:** The first command prints this:

```json
{ "state": "routable" }
```

The second command prints `"ready"` for `adapter` and for `credential`.

**If it fails:** If `routing.state` is `unroutable` and `routing.reason` is absent, read the catalog price of the operation. If the state is `unknown`, the gateway has not published a route plan yet. Read [Catalog failures](../troubleshoot/catalog-failures.md).

**Related settings:**

- `STARPORT_CATALOG_ACQUISITION_ENABLED` controls scheduled provider observations.
- Refer to [Observations, authority, and acceptance](observations-and-authority.md).
