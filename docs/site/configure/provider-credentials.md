---
title: Provider credentials
area: configure
order: 5
summary: Set environment credentials, share stored credentials with some or all accounts, control BYOK, and check a credential from an allowed account.
---

A provider credential pays a provider for a request. It is not a gateway API key. A gateway API key identifies the caller to Starport. Refer to [Keys and roles](../start/keys-and-roles.md) for the difference.

## Credential sources

| Source | Name in usage records | Owner | Where it lives | Who can spend it |
| --- | --- | --- | --- | --- |
| Environment credential | `environment` | The operator | The gateway process environment | Every account whose strategy allows operator credentials |
| Shared credential | `shared` | The operator | Encrypted storage | Every account, or only the granted accounts |
| BYOK credential | `byok` | One account | Encrypted storage for that account | Only that account |

A provider can have one environment credential, many shared credentials, and one BYOK credential for each account. A stored credential needs the master key. Refer to [Run a persistent local gateway](../start/local-persistent.md#keep-the-master-key).

## Order of the sources

The account field `credential_strategy` sets the order in which Starport tries the sources:

| Value | Order |
| --- | --- |
| `operator_first` (default) | Environment, then shared, then BYOK |
| `byok_first` | BYOK, then environment, then shared |
| `byok_only` | BYOK only |

Use `byok_only` to stop an account from spending the operator's credentials. A gateway API key can narrow the strategy of its account with the key metadata field `provider_credential_strategy`. Starport refuses a key value that would widen the account strategy.

When a provider has more than one shared credential, Starport uses the first credential in the list that the account can use.

Starport tries the next source only in two cases:

- The current source has no credential for the provider.
- The provider refuses the credential with an authentication, permission, quota, billing, or rate-limit failure.

A timeout, a cancellation, or an internal failure stops the request. Each try counts against the same attempt budget as the request. When no source can pay, the response is `401` with the message `Provider credentials are not configured.`

## Set an environment credential

Set the variable that the catalog names for the provider in the gateway process environment, such as `OPENAI_API_KEY`. When nothing pays a provider, its page in the console names the accepted variables. To read the value from a secret manager or a file, refer to [Secret references and secret managers](secret-references.md).

Restart the gateway to read a changed environment credential. The console shows this source, but cannot change it.

## Send environment credential requests to an approved origin

Set `STARPORT_<PROVIDER>_INFERENCE_BASE_URL` to send the inference requests for one provider to an origin that you approve, such as a relay. The provider part of the name is the catalog provider ID in upper case, with each hyphen changed to an underscore.

**Audience:** An operator who must send provider traffic through a relay or a private endpoint.

**Before you start:**

- Set an environment credential for the provider. The setting has no effect without one.
- Make sure that the catalog paths of the provider work on the new origin. The value replaces the catalog base URL, and Starport adds each catalog endpoint path to it. Do not repeat a path segment that the catalog paths contain.

**Steps:**

1. Set the origin in the gateway environment:

   ```bash
   export STARPORT_OPENAI_INFERENCE_BASE_URL="https://relay.example.com"
   ```

   For OpenAI, this sends chat completions to `https://relay.example.com/v1/chat/completions`.

2. Restart the gateway.

3. Read the provider status with a gateway API key that has the `admin` or `admin:read` scope:

   ```bash
   curl -sS -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
     "$STARPORT_URL/api/v1/admin/providers" \
     | jq '.providers[] | select(.provider_id == "openai") | .operator_credential'
   ```

4. Send one small inference request to a model of that provider, and look for it in the relay log.

**Expected result:** The gateway starts. The `operator_credential.state` value is `ready`. The relay receives the request.

**If it fails:** Startup stops with an error that names the setting, but not its value. Startup refuses the value when:

- It is not an absolute URL, or it contains a template variable.
- It contains user information, a query, or a fragment.
- It uses a scheme other than `https` or `http`.
- It uses `http` for a host that is not `localhost`, a loopback address, a private address, or a link-local address.
- It names a provider whose endpoints use catalog bindings, such as Azure OpenAI or Ollama. Set the binding fields of that provider instead.

**Related settings:** `STARPORT_<PROVIDER>_INFERENCE_BASE_URL`.

The origin applies only to environment credentials. Shared and BYOK credentials always go to the catalog origin, so the approved origin never receives them. Startup reads the setting once. A catalog refresh does not change it.

## Share a credential with accounts

A shared credential is open to every account, or granted to some accounts. An account that has no grant skips a granted credential and resolves to the next source.

**Audience:** An operator with a gateway API key or console session that holds the `admin` scope.

**Before you start:** Make sure that the gateway has a master key. To grant a credential, get the account IDs from the Accounts page.

**Steps:**

1. In the console, open Providers and select the provider.
2. In the Credential section, select **manage…**.
3. Under Shared, select **Set credential**, or **add credential…** if the provider already has one.
4. Enter a label. Select **Every account**, or select **Only granted accounts** and the accounts.
5. Enter the credential fields and select **Apply credential**.

To change the access of a stored credential later, select **access…** on its row, and then select **Save access**.

The admin API does the same work. This example grants a new OpenAI credential to one account:

```bash
curl --fail-with-body \
  -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
  -H "Content-Type: application/json" \
  -d '{"label":"team-a","credentials":{"api-key":"'"$OPENAI_TEAM_A_KEY"'"},"access":"granted","grants":["team-a"]}' \
  "$STARPORT_URL/api/v1/providers/openai/credentials"
```

**Expected result:** The response is `201` and names the credential `id`, its `access`, and its `grants`. The response never returns the secret.

**If it fails:** A `403` response means that the caller does not hold `admin`. The `admin:read` scope cannot read or change shared credentials.

**Related settings:** The master key settings in [Run a persistent local gateway](../start/local-persistent.md#keep-the-master-key).

| Route | Effect |
| --- | --- |
| `GET /api/v1/providers/{provider}/credentials` | Lists the shared credentials of the provider |
| `POST /api/v1/providers/{provider}/credentials` | Adds a shared credential. An empty `access` means `open`. |
| `PUT /api/v1/providers/{provider}/credentials/{credential_id}` | Changes the secret, the label, the access, or the grants. A new `grants` list replaces the old list. |
| `DELETE /api/v1/providers/{provider}/credentials/{credential_id}` | Removes the credential |

## Control BYOK for an account

The account field `byok_policy` controls the providers for which an account can store its own credential:

| Mode | Effect |
| --- | --- |
| `all` (default) | The account can store a credential for each provider. |
| `selected` | The account can store a credential only for the providers in `providers`. |
| `none` | The account cannot store a credential. It uses only the operator's credentials. |

**Audience:** An operator who holds the `admin` scope.

**Steps:**

1. In the console, open Accounts and select the account.
2. Set **Credential strategy**.
3. Under **May this account bring its own credentials?**, select **For every provider**, **Only for selected providers**, or **Not at all**.
4. Select **Save policy**.

The admin API takes the same fields:

```bash
curl --fail-with-body -X PUT \
  -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
  -H "Content-Type: application/json" \
  -d '{"credential_strategy":"byok_first","byok_policy":{"mode":"selected","providers":["openai"]}}' \
  "$STARPORT_URL/api/v1/admin/accounts/team-a"
```

**Expected result:** The account shows the new strategy and policy.

**If it fails:** A `400` response tells you why Starport refused the body. The `selected` mode needs at least one provider. The `all` and `none` modes take no provider list.

## Store a BYOK credential

An account stores its own credential on its account page, or with the account BYOK routes. The caller needs `provider_keys:write`, or `admin`.

In the console, open Accounts, select the account, and select **add credential…** under **BYOK credentials**. Select the provider, enter the credential fields, and select **Store credential**.

```bash
curl --fail-with-body -X PUT \
  -H "Authorization: Bearer $STARPORT_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"credentials":{"api-key":"'"$OPENAI_API_KEY"'"}}' \
  "$STARPORT_URL/api/v1/accounts/team-a/byok/openai"
```

When the BYOK policy does not allow the provider, the response is `403` with the message `This account may not bring its own credential for provider openai`.

## Check a credential from an allowed account

The validate routes only check that Starport stores a credential. They do not send the credential to the provider. The console shows the result of this check after you apply a credential. To prove that a credential pays, send a request as an account that can spend it.

**Audience:** An operator who added or changed a credential.

**Before you start:** Get a gateway API key for an account that the credential serves. To issue one, add `"account_id":"team-a"` to the body of the key request in [Keys and roles](../start/keys-and-roles.md#use-an-admin-gateway-api-key). The key needs `chat:write` and `activity:read`.

**Steps:**

1. Set the key of the account:

   ```bash
   export TEAM_A_KEY="<gateway-api-key-of-the-account>"
   ```

2. Send one small request to a model of the provider:

   ```bash
   curl --fail-with-body \
     -H "Authorization: Bearer $TEAM_A_KEY" \
     -H "Content-Type: application/json" \
     -d '{"model":"openai/gpt-4o-mini","messages":[{"role":"user","content":"Reply with one word."}]}' \
     "$STARPORT_URL/api/v1/chat/completions"
   ```

3. Read the newest activity record of the key:

   ```bash
   curl -sS -H "Authorization: Bearer $TEAM_A_KEY" \
     "$STARPORT_URL/api/v1/activity?limit=1" | jq '.data[0].credential_source'
   ```

**Expected result:** The request returns `200`. The activity record names the source that paid: `environment`, `shared`, or `byok`.

**If it fails:**

- `401` with `Provider credentials are not configured.`: no source that the account can use holds a credential. Check the access of the shared credential, the strategy, and the BYOK policy.
- A provider authentication or permission failure: the provider refused the stored value. Replace the credential.
- The wrong source paid: check the `credential_strategy` order. An environment credential comes before a shared credential in each order.

**Related settings:** `credential_strategy`, `byok_policy`.
