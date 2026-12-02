---
title: Keys and roles
area: start
order: 3
summary: Compare gateway API keys, scopes, the local admin token, console sessions, and provider credentials.
---

Starport uses four kinds of secret. Each secret proves a different fact, so each has a different owner and lifetime.

## Credential kinds

| Secret | Proves | Owner | Stored as |
| --- | --- | --- | --- |
| Gateway API key | The client identity and its scopes | An account | A SHA-256 lookup hash |
| Local admin token | Presence at the gateway machine | The machine | One file, mode `0600` |
| Console session | A browser that a grant admitted | The browser | A signed HttpOnly cookie |
| Provider credential | Payment to a provider | The operator or an account | The environment or encrypted storage |

A gateway API key never pays a provider. A provider credential never authenticates a client to Starport.

[Authentication and the local admin token](../operate-starport/authentication.md) owns the storage, the prefix, and the revocation rules of the gateway API key and the local admin token.

## Gateway API keys

A gateway API key starts with `STARPORT_`. A client, such as an SDK, usually sends it in the `Authorization: Bearer` header. A browser that `starport ui` opened sends a console session instead. Starport keeps only a lookup hash, so it shows a new key one time only.

The first run of `starport dev` or `starport serve` on an empty local root issues a first key with the wildcard scope `*`. Each `starport dev --ephemeral` session issues a new first key.

## Use an admin gateway API key

Many pages send admin requests with `$STARPORT_ADMIN_KEY`. This variable holds a gateway API key with the `admin` scope or the `*` scope. It is not a different kind of secret.

**Before you start:** Set `STARPORT_API_KEY` to the gateway API key that the first run printed. That key has the `*` scope. Find the gateway URL on the `URL:` line of the start output.

**Steps:**

1. Set the two variables. Use the URL from the start output:

   ```bash
   export STARPORT_URL="http://127.0.0.1:7827"
   export STARPORT_ADMIN_KEY="$STARPORT_API_KEY"
   ```

2. Issue a narrow gateway API key for a client, such as a CI runner:

   ```bash
   curl --fail-with-body \
     -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
     -H "Content-Type: application/json" \
     -d '{"name":"ci-runner","scopes":["chat:write","models:read"]}' \
     "$STARPORT_URL/api/v1/admin/keys"
   ```

**Expected result:** The response holds the new key in the `key.key` field. Save it now, because Starport does not show it again.

**If it fails:** A `401` response means that `STARPORT_ADMIN_KEY` is not set or is not a valid gateway API key. A `403` response means that the key does not hold `admin` or `*`. The admin API also refuses a new key with no scopes.

You can also issue keys in the console under Keys.

## Scopes

Most routes require a scope. The key must hold that scope or the wildcard `*`.

| Scope | Grants |
| --- | --- |
| `chat:write` | Chat completions, responses, and embeddings |
| `embeddings:write` | Embeddings only |
| `images:write`, `audio:write`, `videos:write` | Media generation |
| `rerank:write`, `moderations:write` | Rerank and moderation |
| `batches:write` | Batch jobs |
| `files:read`, `files:write` | Uploaded files |
| `models:read` | Model lists, catalog reads, and model discovery |
| `activity:read` | Request activity and usage |
| `presets:write` | Preset changes |
| `provider_keys:read`, `provider_keys:write` | Account BYOK credentials |
| `admin` | Keys, accounts, shared provider credentials, and the other admin routes |
| `admin:read` | Reads most admin routes, including the catalog and provider diagnostics, and changes nothing. Some reads need `admin`, such as the shared provider credentials and video reconciliation. |
| `*` | Every scope except `scim` |
| `scim` | Directory provisioning. A SCIM token holds this scope and no other scope. |

Only `*` is a wildcard. The `admin` scope does not grant inference scopes. Give an operator's gateway API key `admin` and the inference scopes that it needs, or give it `*`.

A new key from the console gets eleven default inference and read scopes. The defaults do not include `videos:write` or `admin`.

When an operator turns authentication off, each request runs with the anonymous scopes. By default, these are all the account scopes in the table. The default never includes `admin`, `admin:read`, or `scim`. Set `STARPORT_SECURITY_UNAUTHENTICATED_SCOPES` to replace the set. Refer to [Authentication modes](../operate-starport/authentication.md#authentication-modes) for the switch.

## The local admin token

The local admin token proves that the caller is on the gateway machine. It belongs to no account. The gateway writes it to `local-admin-token.json` in the data directory on first start. It holds the scope `*`.

```bash
starport auth status
starport auth token --copy
starport auth rotate
```

`starport auth status` shows the age, the generation, and the exposure of the token. `starport auth rotate` replaces the secret. Rotate the token if you think that another person read it.

## Console sessions

A console session is a signed HttpOnly cookie. The browser cannot read it. A grant creates the session:

- A launch ticket from `starport ui` or from the start output.
- The local admin token, pasted on the first-contact page.
- An identity provider assertion, after you configure one.

`starport ui` reads the token file directly. It works when the gateway is down or refuses requests. Refer to [Identity providers and account selection](../operate-starport/identity.md) for identity providers.

## Provider credentials

A provider credential comes from one of three sources:

- `environment`: an environment credential. The operator sets it in the gateway process environment.
- `shared`: a shared credential. The operator stores it in encrypted storage and opens it to every account or grants it to some accounts.
- `byok`: an account stores its own credential in encrypted storage for that account. Only this source is BYOK.

The account field `credential_strategy` sets the order. The values are `operator_first`, `byok_first`, and `byok_only`. The default is `operator_first`. Each usage record names the source that paid as `credential_source`. Refer to [Provider credentials](../configure/provider-credentials.md) to set each source.

A stored credential needs the master key. Refer to [Run a persistent local gateway](local-persistent.md#keep-the-master-key).
