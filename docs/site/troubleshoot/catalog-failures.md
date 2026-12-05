---
title: Catalog failures
area: troubleshoot
order: 2
summary: Find why a model in the catalog does not route, and correct a missing credential, a provider incident, a missing authority, a stale source, or a rejected generation.
---

A catalog failure stops a model from routing while the gateway process runs. This topic connects each symptom to a field in the admin catalog status or the provider status.

## Status routes for diagnosis

Both routes accept a gateway API key with the `admin` or the `admin:read` scope. A console session from the gateway host can also read the catalog status. The `POST` routes on this page need the `admin` scope. Refer to [Use an admin gateway API key](../start/keys-and-roles.md#use-an-admin-gateway-api-key) to set `$STARPORT_URL` and `$STARPORT_ADMIN_KEY`.

```bash
curl -sS -H "Authorization: Bearer $STARPORT_ADMIN_KEY" "$STARPORT_URL/api/v1/admin/catalog/status"
curl -sS -H "Authorization: Bearer $STARPORT_ADMIN_KEY" "$STARPORT_URL/api/v1/admin/providers"
```

| Field | Route | Meaning |
| --- | --- | --- |
| `runtime.usable` | catalog status | The runtime serves a catalog now. |
| `runtime.fallback` | catalog status | `true` while the runtime has no generation from its upstream source. `runtime.fallback_reason` is `awaiting_source` or `source_unavailable`. With the `embedded` source, the flag is `false`. The flag does not name the generation that routes. |
| `freshness.catalog` | catalog status | `current`, `warn`, `critical`, or `unknown`. |
| `route_validation.state` | catalog status | `unknown`, `pending`, `accepted`, or `rejected`. |
| `providers[].operator_credential.state` | provider status | The state of the environment credential of the provider: `ready`, `not_configured`, `denied`, `invalid`, `unavailable`, or `refreshing`. It does not report shared or BYOK credentials. |

## No usable provider credential

A model can be in the catalog while no provider can carry a request for it. Catalog membership comes from the catalog generation. A callable offering also needs a provider credential that the gateway can use.

**Symptom.** `starport models search <name>` finds the model. A request to the model fails with a provider credential error.

**Check.** Each account uses its own credential sources. Find the account of the failed request and the provider of the model. Then read the strategy of the account and the shared credentials of the provider. The second command needs the `admin` scope.

```bash
set -o pipefail
ACCOUNT_ID="<account-id>"
PROVIDER_ID="<provider-id>"
curl --fail-with-body -sS -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
  "$STARPORT_URL/api/v1/admin/accounts/$ACCOUNT_ID" | jq '{credential_strategy, byok_policy, access}'
curl --fail-with-body -sS -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
  "$STARPORT_URL/api/v1/providers/$PROVIDER_ID/credentials" | jq '.credentials[] | {id, access, grants}'
```

- `credential_strategy` gives the sources that the account tries, in order. `byok_only` uses only a BYOK credential of the account. Refer to [Order of the sources](../configure/provider-credentials.md#order-of-the-sources).
- A shared credential serves the account only when its `access` is `open`, or its `access` is `granted` and its `grants` include the account.
- If the strategy allows the environment credential, read the provider status. The value `not_configured` with the reason `credential_not_configured` means that the gateway has no environment credential for that provider.

**Correction.** Give the account a credential in a source that its strategy allows: an environment credential, a shared credential with access for the account, or a BYOK credential. Refer to [Provider credentials](../configure/provider-credentials.md). For an environment credential, set a credential that the Starmap profile of the provider declares, or use a secret reference. Then refresh the provider credentials, or restart the gateway:

```bash
rm -f refresh.json
curl --fail-with-body -sS -o refresh.json -X POST -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
  "$STARPORT_URL/api/v1/admin/providers/refresh" \
  && jq '{failure_count, failures, configured_providers}' refresh.json
```

**Verification.** The refresh route answers `200` also when a credential source fails, so read the result and the provider status. For an environment credential, run this check. Each item in `failures` names a `provider_id` and a `reason` without the secret:

```bash
rm -f providers.json
jq -e --arg p "$PROVIDER_ID" '.failure_count == 0 and any(.configured_providers[]; . == $p)' refresh.json \
  && curl --fail-with-body -sS -o providers.json -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
    "$STARPORT_URL/api/v1/admin/providers" \
  && jq -e --arg p "$PROVIDER_ID" 'any(.providers[]; .provider_id == $p and .operator_credential.state == "ready")' providers.json \
  || { echo "FAIL: the environment credential of $PROVIDER_ID is not ready"; false; }
```

The command prints `true`. For a shared or BYOK credential, send a request as the account. Refer to [Check a credential from an allowed account](../configure/provider-credentials.md#check-a-credential-from-an-allowed-account).

## Provider incident

**Symptom.** The provider status shows an `incident` for the provider. Requests to the provider fail or are slow.

**Check.** Read the incident record of the provider. Use the catalog provider ID, such as `openai`:

```bash
export PROVIDER_ID="openai"
curl -sS -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
  "$STARPORT_URL/api/v1/admin/providers/$PROVIDER_ID/incidents"
```

The `log` field holds the incident history from the status page of the provider. The `observed` field lists each change that this gateway saw, with its `indicator`, `description`, and `observed_at`. A `404` response means that the catalog has no provider with that ID.

**Correction.** Wait for the provider to clear the incident. The `incident` field leaves the provider status when the status page of the provider reports no incident.

## No accepted authority

The startup policy `require_authority` binds catalog permission to one Starmap authority and one policy.

**Symptom.** Requests fail with `Catalog permission is unavailable.` Diagnostic routes still answer.

**Check.** Confirm that `STARPORT_CATALOG_SOURCE` is `starmap`. Confirm that `STARPORT_CATALOG_SOURCE_AUTHORITY_ID` and `STARPORT_CATALOG_SOURCE_POLICY_ID` match the upstream authority. Confirm that `STARPORT_CATALOG_ACQUISITION_ENABLED` is `false`.

**Correction.** Restore the connection to the authority. If the native permission clock is on, qualify the host time service. Refer to [Run a central Starmap server](../operate-starmap/central-server.md).

## Stale source

**Symptom.** `freshness.catalog` is `warn` or `critical`, or `freshness.source_check` is `critical`.

**Check.** If `runtime.fallback` is `false`, the runtime has a generation from its source, the accepted head still routes, and the source is late. If `runtime.fallback` is `true`, the runtime has no generation from its source. Read `runtime.fallback_reason` for the cause, and `route_validation.accepted.generation_id` for the generation that routes.

**Correction.** Restore the source. Then start a refresh, and read the run at the `Location` header that the route returns:

```bash
set -o pipefail
curl --fail -sS -X POST -D - -o /dev/null -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
  "$STARPORT_URL/api/v1/admin/catalog/refresh" | grep -i '^location:'
export RUN_PATH="<path-from-the-location-header>"
curl --fail-with-body -sS -o run.json -H "Authorization: Bearer $STARPORT_ADMIN_KEY" "$STARPORT_URL$RUN_PATH" \
  && jq '{state, reason, changed, generation_id}' run.json && jq -e '.state == "succeeded"' run.json
```

**Verification.** The run `state` is `succeeded`, and the last line is `true`. When the source had a new generation, `changed` is `true`. A `failed` run names a `reason`, such as `source_unavailable` or `timed_out`. While the run `state` is `accepted` or `running`, read the run again later.

## Rejected generation

A new generation must pass the route checks of Starport before it becomes the accepted head. A rejected generation leaves the accepted head unchanged.

**Symptom.** `route_validation.state` is `rejected`.

**Check.** Read `route_validation.rejected.generation`, `route_validation.rejected.reason`, and `route_validation.rejected.at`. The reason is one of these values:

| Reason | Meaning |
| --- | --- |
| `route_validation_failed` | Starport could not make a route plan from the generation. |
| `stale_lease_epoch` | This instance lost the runtime lease during the check. |
| `accepted_head_conflict` | Another instance moved the accepted head first. |
| `runtime_generation_capacity` | Retained requests delay the activation. |
| `internal_error` | The check failed without a safe cause. Read the gateway log. |

**Correction.** Correct the cause that the reason names. Then wait for the next publication or start a refresh.

A missing adapter or a missing price does not reject a generation. The generation becomes the accepted head, and route planning excludes only that offering. To find why one offering does not route, refer to [Membership and routability](../catalog-lifecycle/routability.md).

If the runtime reports an unrecognized journal, refer to [Starmap state recovery and unrecognized journals](../operate-starmap/journals-and-recovery.md).

## Diagnose a catalog failure

**Audience:** An operator with a gateway API key that has the `admin` or `admin:read` scope, or shell access to the gateway host.

**Before you start:**

- Set `$STARPORT_URL` and `$STARPORT_ADMIN_KEY`. Refer to [Use an admin gateway API key](../start/keys-and-roles.md#use-an-admin-gateway-api-key). A key with the `admin:read` scope can read each status.
- Confirm that `GET /health/live` returns `200`.
- Install `jq` for the verification command.

**Steps:**

1. Read the admin catalog status.
2. Compare `runtime`, `freshness`, and `route_validation` with the sections above.
3. Read the provider status for the provider of the failed model.
4. Correct the cause that the status names.
5. Read the admin catalog status again.

**Expected result:**

`runtime.usable` is `true`. `route_validation.state` is `accepted`. The provider credential state is `ready`.

**Verification:**

```bash
rm -f status.json
curl --fail-with-body -sS -o status.json -H "Authorization: Bearer $STARPORT_ADMIN_KEY" "$STARPORT_URL/api/v1/admin/catalog/status" \
  && jq '{usable: .runtime.usable, state: .route_validation.state, reason: .route_validation.rejected.reason}' status.json \
  && jq -e '.runtime.usable == true and .route_validation.state == "accepted"' status.json \
  || { echo "FAIL: the catalog is not usable, or the newest generation is not accepted"; false; }
```

The last line is `true`. Then repeat the request that failed. It must succeed.

**If it fails:** Collect the catalog status, the provider status, and the log lines with the `request_id` of a failed request. Then read [Recover without a console session](recovery.md).

**Related settings:**

- `STARPORT_CATALOG_SOURCE_STARTUP_POLICY` selects `prefer_source`, `require_source`, `require_authority`, or `prefer_local`.
- `STARPORT_CATALOG_SOURCE_MAX_AGE` sets the age at which the catalog becomes stale. The default is `6h`.
- Refer to [Catalog updates](../operate-starport/catalog-updates.md).
