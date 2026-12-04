---
title: Accounts, teams, and budgets
area: operate-starport
order: 3
summary: Create accounts and account templates, limit the providers and models of an account, form teams and account grants, and set and check budgets.
---

An account owns gateway API keys, BYOK provider credentials, limits, and usage. A team groups identity users, and a grant gives a user or a team access to an account. This topic tells you how to create each one with the admin API, and how to prove that the access rules and the budgets work.

Starport has no CLI commands for accounts, templates, teams, or grants. Use the admin API or the console Gateway pages: Accounts, Members, and Teams. Each command on this page needs an admin gateway API key in `$STARPORT_ADMIN_KEY`. Refer to [Keys and roles](../start/keys-and-roles.md#use-an-admin-gateway-api-key). `$STARPORT_URL` is the gateway address, for example `http://127.0.0.1:7827`.

## Accounts

`POST /api/v1/admin/accounts` creates an account. It returns `201` with the account object.

| Field | Value |
| --- | --- |
| `id` | Required. 1 to 255 letters, digits, `_`, or `-`. |
| `name` | A display name |
| `template` | The ID of an account template. Refer to [Account templates](#account-templates). |
| `limits` | The account limits. Refer to [Limits and budgets](#limits-and-budgets). |
| `credential_strategy` | `operator_first` (default), `byok_first`, or `byok_only` |
| `byok_policy` | `{"mode": "all"}`, `{"mode": "none"}`, or `{"mode": "selected", "providers": ["<provider>"]}` |
| `access` | The providers and models that the account can reach. Refer to [Provider and model access](#provider-and-model-access). |
| `metadata` | Free-form values |
| `active` | `false` disables the account |

- A second account with the same `id` gets `409` with `An account with this id already exists`.
- `PUT /api/v1/admin/accounts/{account_id}` changes only the fields that it names. A `limits` object replaces all of the earlier limits. `"access": []` removes all access entries.
- `DELETE /api/v1/admin/accounts/{account_id}` refuses an account that still holds gateway API keys, with `409`.
- With no configured storage, each account route returns `503` with `Account management is not configured`.

A gateway API key belongs to one account for its full life. Set `account_id` when you create the key. An empty `account_id` gives the key to the default account. A key cannot move to another account or another team.

## Account templates

A template holds account defaults. `POST /api/v1/admin/account-templates` creates one with `id`, `name`, `limits`, `credential_strategy`, `byok_policy`, and `access`. It returns `201`. `GET /api/v1/admin/account-templates` returns `{"templates": [...], "count": N, "pagination": {...}}`.

A template applies only when Starport creates an account. Starport copies `limits`, `credential_strategy`, `byok_policy`, and `access` from the template into the new account. A field in the account request replaces the value from the template. A later change to the template, or its deletion, does not change accounts that already exist. An unknown template gets `400` with `Unknown account template: <id>`.

## Provider and model access

The `access` field is a list of entries: `[{"provider": "<provider>", "models": ["<model>"]}]`.

| Access | Result |
| --- | --- |
| No `access` field, or an empty list | The account reaches each provider and each model. |
| A provider that has an entry with no `models` | The account reaches each model of that provider. |
| A provider that has an entry with `models` | The account reaches only the named models on that provider. |
| A provider that has no entry | The account cannot reach that provider. |

For requests, a model in `models` matches the canonical model ID, the `provider/provider_model_id` form, or `*`. Use the `provider/provider_model_id` form, because it names one offering exactly.

A request for a model that the account cannot reach gets `404` with `not_found_error` and `model is not in the catalog`. The answer is the same as for an unknown model, so it does not disclose the model.

The model list (`GET /v1/models`) compares the access entry with the bare provider model ID only. Thus a model that you name in the `provider/provider_model_id` form can be absent from the model list while requests to it succeed.

## Teams and account grants

Teams and grants are part of the people plane. They need a configured identity provider. Without one, each team, membership, and grant route returns `503` with `Identity is not configured for this gateway`. Refer to [Identity providers and account selection](identity.md).

| Action | Request | Result |
| --- | --- | --- |
| Create a team | `POST /api/v1/admin/teams` with `{"name": "...", "budget": {"limit": N, "interval": "month"}}` | `201` with the `id`, `name`, `budget`, and `revision` of the team. Starport makes the `id`. |
| Change a team | `PUT /api/v1/admin/teams/{team_id}` with `name`, `budget`, and the `revision` that you read | A full replacement. An absent `budget` removes the budget. A stale `revision` gets `409`. |
| Add a member | `PUT /api/v1/admin/teams/{team_id}/members/{user_id}` with no body | `201`. A second add gets `409`. |
| Grant an account to a user | `POST /api/v1/admin/account-grants` with `{"account_id": "...", "user_id": "..."}` | `201` |
| Grant an account to a team | `POST /api/v1/admin/account-grants` with `{"account_id": "...", "team_id": "..."}` | `201` |
| Remove a grant | `DELETE /api/v1/admin/account-grants?account_id=...&team_id=...` or `&user_id=...` | The grant is removed. |
| Set a user role | `PUT /api/v1/admin/users/{user_id}/role` with `{"role": "member"}`, `"auditor"`, or `"admin"` | Refer to [Identity roles](identity.md#identity-roles). |

A grant names exactly one user or one team. Starport does not check that the account exists when it records the grant. For a team that a SCIM directory manages, the directory owns the name, the members, and the existence of the team. The admin API refuses a rename, a delete, and a member change with `409` and `the directory manages this team. Change it in the directory.` The admin API accepts a `budget` change that sends the current `name`, and account grants to the team.

A grant decides which accounts an identity session can use. A team budget meters only the gateway API keys that name the team in `team_id`.

## Limits and budgets

An account and a gateway API key take the same `limits` object:

```json
{
  "requests": {"limit": 600, "window_seconds": 60},
  "spend": {"limit": 5000000000, "interval": "month"},
  "tokens": {"limit": 2000000, "interval": "day"},
  "stored_bytes": 1073741824,
  "outstanding_jobs": 10
}
```

- `spend.limit` is in nano-USD. `5000000000` is 5 USD.
- `interval` is `day`, `week`, or `month`. Each window is fixed in UTC.
- A team has a spend budget only, in its `budget` field.
- Budgets apply to chat completions, responses, embeddings, rerank, moderations, images, speech, video submission, and batch creation.

Starport checks each budget that applies to the request: the account, the key, and the team of the key. The budget with the least remaining amount sets these response headers:

| Header | Value |
| --- | --- |
| `X-Starport-Budget-Spend-Limit`, `X-Starport-Budget-Tokens-Limit` | The limit |
| `X-Starport-Budget-Spend-Remaining`, `X-Starport-Budget-Tokens-Remaining` | The amount that is left |
| `X-Starport-Budget-Spend-Reset`, `X-Starport-Budget-Tokens-Reset` | The end of the window, in Unix seconds |
| `X-Starport-Budget-Spend-Scope` | `account`, `key`, or `team` |
| `X-Starport-Budget-Tokens-Scope` | `account` or `key` |

When a budget is used up, the next request gets `402` with `permission_error` and this message. The response has no `Retry-After` header.

```text
Insufficient quota: <scope> <spend|token> budget exhausted for the current <interval> window
```

Before each provider call, Starport also reserves the largest possible cost of the request. For tokens, this is the input limit and the output limit of the model, from the catalog. For spend, it is the price of those token counts. If the budget that is left cannot hold the reservation, the request gets `402` with `permission_error` and `The request exceeds available budget capacity.` No provider gets the request. When the catalog has no limits or no prices for the model, a request under a budget gets `503` with `The selected offering has no verified billing bound for this request.`

A refusal of a used-up budget increases `starport_budget_refusals_total` with the labels `scope` and `dimension`, and emits a `budget.exhausted` event. A refusal of the reservation does neither. Refer to [Diagnostics and observability](observability.md).

## Create a limited account and prove its rules

**Audience:** An operator who gives a customer or a team its own account with limited models and a budget.

**Before you start:**

- Get an admin gateway API key in `$STARPORT_ADMIN_KEY`.
- Choose one model that the account can use and one model that it cannot use. Get their `provider/provider_model_id` forms from the console Models page.
- Make sure that a provider credential can serve the allowed model.

**Steps:**

1. Create a template with the access rule and a small daily token budget.
2. Create an account from the template.
3. Create a gateway API key for the account.
4. Send a request to the allowed model, a request to the other model, and a request after the budget is used up.

```bash
ALLOWED_MODEL="<provider>/<provider-model-id>"
OTHER_MODEL="<other-provider>/<other-provider-model-id>"
PROVIDER="${ALLOWED_MODEL%%/*}"
rm -f template.json account.json
curl --fail-with-body -sS -o template.json -X POST "$STARPORT_URL/api/v1/admin/account-templates" \
  -H "Authorization: Bearer $STARPORT_ADMIN_KEY" -H "Content-Type: application/json" \
  -d "{\"id\":\"trial\",\"name\":\"Trial\",\"access\":[{\"provider\":\"$PROVIDER\",\"models\":[\"$ALLOWED_MODEL\"]}],\"limits\":{\"tokens\":{\"limit\":1,\"interval\":\"day\"}}}" &&
  curl --fail-with-body -sS -o account.json -X POST "$STARPORT_URL/api/v1/admin/accounts" \
    -H "Authorization: Bearer $STARPORT_ADMIN_KEY" -H "Content-Type: application/json" \
    -d '{"id":"acme","name":"Acme","template":"trial"}' &&
  jq '{id, access, limits}' account.json &&
  CREATED=$(curl --fail-with-body -sS -X POST "$STARPORT_URL/api/v1/admin/keys" \
    -H "Authorization: Bearer $STARPORT_ADMIN_KEY" -H "Content-Type: application/json" \
    -d '{"name":"acme-test","account_id":"acme","scopes":["chat:write","models:read"]}') &&
  ACME_KEY=$(jq -er '.key.key | select(length > 0)' <<<"$CREATED") &&
  KEY_ID=$(jq -er '.key.id | select(length > 0)' <<<"$CREATED") &&
  echo "key: $KEY_ID" ||
  echo "FAIL: a setup request failed. Read the error body in template.json or account.json, or the key response above."
```

**Expected result:** The account response shows the `access` and `limits` values from the template. The last line shows `key:` and the key ID. No line starts with `FAIL`.

**Verification:**

```bash
ask() {
  rm -f "$2-headers.txt" "$2.json"
  curl -sS -D "$2-headers.txt" -o "$2.json" -w '%{http_code}' -X POST "$STARPORT_URL/v1/chat/completions" \
    -H "Authorization: Bearer $ACME_KEY" -H "Content-Type: application/json" \
    -d "{\"model\":\"$1\",\"messages\":[{\"role\":\"user\",\"content\":\"Say hi\"}]}"
}
ALLOWED_STATUS=$(ask "$ALLOWED_MODEL" allowed)
OTHER_STATUS=$(ask "$OTHER_MODEL" other)
echo "allowed model: $ALLOWED_STATUS $(jq -r '.error.message // empty' allowed.json)"
echo "other model: $OTHER_STATUS"
grep -i '^x-starport-budget-tokens' allowed-headers.txt
[ "$ALLOWED_STATUS" = 402 ] &&
  grep -qi '^x-starport-budget-tokens-scope: *account' allowed-headers.txt &&
  [ "$OTHER_STATUS" = 404 ] &&
  echo "PASS: the access rule and the account budget apply" ||
  echo "FAIL: expected 402 with an account token budget, then 404"
```

The last line starts with `PASS`:

1. The request to the allowed model returns `402` with `The request exceeds available budget capacity.` The headers show `X-Starport-Budget-Tokens-Limit: 1` and `X-Starport-Budget-Tokens-Scope: account`. The access rule let the request through, and the token budget of 1 cannot hold the largest possible token count of the request. No provider gets the request.
2. The request to the other model returns `404`, because the account cannot reach that model.

To see the attribution of the requests, read the activity of the key and the totals of the account:

```bash
rm -f activity.json account-usage.json
curl --fail-with-body -sS -o activity.json -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
  "$STARPORT_URL/api/v1/admin/activity?key_id=$KEY_ID" &&
  jq '.data[] | {request_id, account_id, key_id, status, status_code}' activity.json &&
  curl --fail-with-body -sS -o account-usage.json -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
    "$STARPORT_URL/api/v1/accounts/acme/usage/providers" &&
  jq . account-usage.json ||
  echo "FAIL: an activity or usage read failed. Read the error body in activity.json or account-usage.json."
```

Starport writes a usage record in the background, so a record can show a few seconds after the request. Each usage record holds `account_id`, `team_id`, and `key_id`. The last part of the output gives the totals of the account for each provider. No response header names the account.

**If it fails:**

- If the first request returns `404`, the allowed model is not in the catalog or the access entry does not match it. Read the account with `GET /api/v1/admin/accounts/acme` and compare `access` with the model.
- If the first request returns `503` with `no verified billing bound`, the catalog has no token limits for the model. Select another model.
- If the first request returns another `503`, no provider credential can serve the model. Refer to [Catalog failures](../troubleshoot/catalog-failures.md).

### Prove a team budget

**Audience:** An operator who gives a team a spend budget.

**Before you start:**

- The gateway has an identity provider. Refer to [Identity providers and account selection](identity.md).
- Use `$STARPORT_ADMIN_KEY` and `$ALLOWED_MODEL` from the procedure above. The catalog offering of the model must have token limits and a text chat price. The request must reserve more than 1 nano-USD, so a zero price does not work. A reservation equal to the remaining limit fits.
- Make sure that each spend budget and each token budget of the canonical account has room for the request. Each budget uses its current window.

**Steps:**

1. Create a team with a spend budget of 1 nano-USD for each day, and a key that names the team. The key belongs to the canonical account, because the request does not name an account:

   ```bash
   set -o pipefail
   TEAM_ID=$(curl --fail-with-body -sS -X POST "$STARPORT_URL/api/v1/admin/teams" \
     -H "Authorization: Bearer $STARPORT_ADMIN_KEY" -H "Content-Type: application/json" \
     -d '{"name":"budget-test","budget":{"limit":1,"interval":"day"}}' | jq -er '.id') \
     && TEAM_KEY=$(curl --fail-with-body -sS -X POST "$STARPORT_URL/api/v1/admin/keys" \
     -H "Authorization: Bearer $STARPORT_ADMIN_KEY" -H "Content-Type: application/json" \
     -d "{\"name\":\"team-test\",\"team_id\":\"$TEAM_ID\",\"scopes\":[\"chat:write\"]}" | jq -er '.key.key') \
     && echo "$TEAM_ID"
   ```

2. Send one request with your own request ID. The prompt includes the request ID, so the response cache cannot answer it:

   ```bash
   rm -f budget-headers.txt budget.json
   REQUEST_ID="team-budget-$(date +%s)-$RANDOM"
   STATUS=$(curl -sS -D budget-headers.txt -o budget.json -w '%{http_code}' -X POST "$STARPORT_URL/v1/chat/completions" \
     -H "Authorization: Bearer $TEAM_KEY" -H "Content-Type: application/json" \
     -H "X-Request-Id: $REQUEST_ID" \
     -d "{\"model\":\"$ALLOWED_MODEL\",\"messages\":[{\"role\":\"user\",\"content\":\"Reply with one word. Check $REQUEST_ID.\"}]}")
   echo "status $STATUS"; grep -i '^x-starport-budget-spend' budget-headers.txt; jq -r '.error.message' budget.json
   [ "$STATUS" = 402 ] && grep -qi '^x-starport-budget-spend-scope: *team' budget-headers.txt \
     || { echo "FAIL: the team budget did not refuse the request"; false; }
   ```

3. Read the usage record of that request. Starport writes the record in the background, so the loop reads the activity up to 10 times, with 1 second between reads:

   ```bash
   for attempt in 1 2 3 4 5 6 7 8 9 10; do
     curl --fail-with-body -sS "$STARPORT_URL/api/v1/admin/activity?request_id=$REQUEST_ID" \
       -H "Authorization: Bearer $STARPORT_ADMIN_KEY" -o activity.json \
       && jq -e '.data | length > 0' activity.json > /dev/null && break
     sleep 1
   done
   jq -e --arg id "$REQUEST_ID" --arg team "$TEAM_ID" \
     'any(.data[]; .request_id == $id and .team_id == $team and .status_code == 402)' activity.json \
     && jq '.data[] | {request_id, team_id, status_code}' activity.json \
     || { echo "FAIL: no usage record of $REQUEST_ID with team $TEAM_ID and status 402"; false; }
   ```

**Expected result:**

- Step 2 prints `status 402` and `The request exceeds available budget capacity.` The headers show `X-Starport-Budget-Spend-Limit: 1` and `X-Starport-Budget-Spend-Scope: team`. If a budget of the canonical account cannot hold the request, the budget headers can name the `account` scope, and the check prints a `FAIL` line.
- Step 3 prints `true`, and then your request ID, the team ID of step 1 in `team_id`, and `"status_code": 402`. No step prints a `FAIL` line.

**If it fails:**

- `503` with `Identity is not configured for this gateway` in step 1: the gateway has no identity provider.
- `503` with `no verified billing bound` in step 2: the catalog offering has no token limits or no text chat price for the model. Select another model.
- `402` with `Insufficient quota:` and `budget exhausted` in step 2: a budget was already exhausted before the request. The message names its scope. Starport refuses this request before it writes a usage record, so step 3 shows no record. Wait for the next window, or use a budget that has capacity.
- No record in step 3 after 10 reads: the gateway did not write the record. Look in the gateway log for a usage record message with your request ID.

**Related settings:**

- To remove the test objects, delete the key with `DELETE /api/v1/admin/keys/$KEY_ID`, then the account, then the template.
- To remove the team test objects, delete the team key, then the team with `DELETE /api/v1/admin/teams/$TEAM_ID`.
