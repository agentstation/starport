---
title: Errors and limits
area: api-compatibility
order: 10
summary: Read the error body of each API family, tell gateway refusals from provider failures, and learn the rate limits, budgets, request limits, and guardrails.
---

Starport writes an error in the format of the route that the client called. This topic gives the error bodies, the status codes, and the limits that cause a refusal.

## Error bodies

The OpenAI family, under `/v1`, writes an OpenAI error object:

```json
{
  "error": {
    "message": "Insufficient API key scope",
    "type": "permission_error"
  }
}
```

The object can also contain `param` and `code`.

The OpenRouter client routes write an OpenRouter error object. These routes are chat completions, embeddings, reranking, images, audio, videos, and the model, provider, author, and catalog routes. The refusals of the authentication, scope, rate limit, budget, and request size checks also use this object on all of `/api/v1`.

```json
{
  "error": {
    "code": 403,
    "message": "Insufficient API key scope",
    "metadata": { "error_type": "permission_error" }
  }
}
```

The OpenRouter `code` is the HTTP status. The `error_type` value is the same as the OpenAI `type` value.

The management routes under `/api/v1` write the plain error object `{"error":{"message":"...","type":"..."}}` after the request passes the checks. These routes are presets, activity, BYOK, shared credentials, and the admin routes. `/v1/files` also writes this object. These admin routes are exceptions and write the OpenRouter error object: `POST /api/v1/admin/providers/refresh`, `GET /api/v1/admin/catalog/status`, `POST /api/v1/admin/catalog/refresh`, `GET /api/v1/admin/catalog/refreshes/{run_id}`, and `DELETE /api/v1/admin/catalog/refreshes/{run_id}`.

## Status codes

Starport refuses some requests before it calls a provider. Other errors come from the provider. A provider error and a gateway refusal can have the same status, so read the message.

### Gateway refusals

This table shows the common gateway refusals. It is not a full list.

| Status | Type | Message | Cause |
| --- | --- | --- | --- |
| `400` | `invalid_request_error` | Changes with the request | The request is not valid. The `param` field can name the bad field. |
| `400` | `guardrail_refusal` | `guardrail <check> refused the <request or response>: <reason>` | A guardrail refused the text. Refer to [Guardrails](#guardrails). |
| `401` | `authentication_error` | `Missing API key`, `Invalid API key`, or `API key has expired` | The gateway API key is missing, unknown, or expired. |
| `401` | `authentication_error` | `Not authenticated` or `Authentication is required` | The route needs a caller and the request has none. |
| `401` | `authentication_error` | ``This console session is no longer valid. Run `starport ui` to open a new one`` | The console session expired, or `starport auth rotate` ended it. |
| `401` | `authentication_error` | `Provider credentials are not configured.` | The gateway API key is valid, but the gateway has no provider credential for the selected provider. Add a provider credential, or select another model. |
| `401` | `authentication_error` | `Provider credentials are unavailable.` | The provider refused this environment credential before, so Starport does not send it again. Replace the environment credential. |
| `402` | `permission_error` | `Insufficient quota: <scope> <dimension> budget exhausted for the current <interval> window` | A gateway budget is empty. Refer to [Budgets](#budgets). |
| `402` | `permission_error` | `The request exceeds available budget capacity.` | The budget that is left cannot hold the largest possible cost of the request. Refer to [Budgets](#budgets). |
| `402` | `permission_error` | `Reading <file> would pass this account's spend budget.` or `Reranking with <model> would pass this account's spend budget.` | The spend budget that is left cannot hold the lowest catalog price of the document read or the rerank. |
| `403` | `permission_error` | `Insufficient API key scope`, `Admin access required`, `API key is disabled`, or `Account or key access denied` | The key cannot use the route. |
| `404` | `not_found_error` | `The requested endpoint does not exist`, or a message that names the missing resource | The route, model, preset, file, or job does not exist for this account. |
| `405` | `invalid_request_error` | `Method not allowed` | The route does not accept the HTTP method. |
| `409` | `account_selection_required` | `Select an account with X-Starport-Account-ID` | A console session can use more than one account. Send the `X-Starport-Account-ID` header. |
| `413` | `invalid_request_error` | `Request body is <n> bytes, above the <limit> byte limit` or `Request body is above the <limit> byte limit` | The body is larger than the limit. Refer to [Request limits](#request-limits). |
| `429` | `rate_limit_error` | `Rate limit exceeded: <holder> request limit`. The holder is `account`, `key`, `deployment default key`, or `console session`. | The request limit of that holder is full. Refer to [Rate limits](#rate-limits). The response has a `Retry-After` header. |
| `429` | `rate_limit_error` | `outstanding job limit exceeded: <n> outstanding jobs reach the <bound> outstanding job bound` | The account has the maximum number of open video jobs and batches. The response has no `Retry-After` header. Send the request again after a job ends. |
| `503` | `service_unavailable` | `routing error for model <model>: ...` | No route can serve the request now. |
| `503` | `server_error` | `The catalog is not available.` or `Authorization is temporarily unavailable` | The gateway cannot read the catalog or its key store. The response has a `Retry-After` header. |
| `504` | No body | No message | The request did not finish in `STARPORT_SERVER_REQUEST_TIMEOUT`. |

### Provider failures

Starport changes each provider failure into one status. The message comes from the provider failure.

| Status | Type | Cause |
| --- | --- | --- |
| `401` | `authentication_error` | The provider refused the provider credential. |
| `402` | `permission_error` | The provider reported a billing or quota failure. |
| `403` | `permission_error` | The provider refused the request. |
| `404` | `not_found_error` | The provider does not know the model or resource. |
| `408` | `invalid_request_error` | The client cancelled the request. |
| `429` | `rate_limit_error` | The provider rate limit is full. The response has no `Retry-After` header. |
| `502` | `service_unavailable` | Starport cannot reach the provider. |
| `503` | `service_unavailable` | The provider is not available. |
| `504` | `service_unavailable` | The provider did not answer in time. |

## Rate limits

Starport counts requests for each account and each key that has a request limit. If a key has no request limit of its own, the deployment default applies to the key. A team has no request limit. A team limit applies only to budgets.

A console session counts on its own meter in place of the deployment default. One console page reads several resources, so the deployment default of a key would refuse an ordinary console session. The console session meter is ten times the deployment default and at least 600 requests a minute. All console sessions that run as one key share the meter, and the API requests of that key do not use it. A request limit on the key or on the account still applies to a console session.

The `429` message names the meter that refused the request:

| Holder in the message | Meter |
| --- | --- |
| `account` | The request limit of the account |
| `key` | The request limit set on the key |
| `deployment default key` | The deployment default, for a key with no request limit of its own |
| `console session` | The console session meter |

The tightest limit sets these response headers:

| Header | Meaning |
| --- | --- |
| `X-RateLimit-Limit` | The request limit of the window |
| `X-RateLimit-Remaining` | The requests that remain in the window |
| `X-RateLimit-Reset` | The end of the window, in Unix seconds |
| `X-RateLimit-Scope` | `account` or `key`. The deployment default and the console session meter report `key`. |
| `Retry-After` | Seconds to wait. A `429` refusal from the gateway request limit adds it. |

| Setting | Default |
| --- | --- |
| `STARPORT_SECURITY_ENABLE_RATE_LIMITING` | `true` |
| `STARPORT_RATE_LIMITING_DEFAULT_REQUESTS_PER_MINUTE` | `60` |
| `STARPORT_RATE_LIMITING_WINDOW_SIZE` | `1m` |

After a `429` refusal with the `Rate limit exceeded:` message, wait for the `Retry-After` value, and then send the request again. The job limit refusal and a provider `429` error have no `Retry-After` header. Use a backoff in the client for them.

## Budgets

A budget limits spend or tokens for an account or a key in an interval. A team budget limits spend only. Starport reserves budget before each provider attempt. `STARPORT_BUDGET_ADMISSION_MODE=atomic` is the only supported mode. Only routes that start paid work check a budget. A read of a job or a file does not. A cache hit does not skip a required budget check.

[Limits and budgets](../operate-starport/accounts-and-teams.md#limits-and-budgets) owns the budget fields, the `X-Starport-Budget-*` response headers, and the budget refusals. Refer to [Keys and roles](../start/keys-and-roles.md) for the scopes and limits of a key.

## Request limits

| Setting | Default | Effect |
| --- | --- | --- |
| `STARPORT_SERVER_MAX_REQUEST_SIZE` | `33554432` | The largest request body in bytes on each route except `/v1/files`. A larger body gets `413`. |
| `STARPORT_FILES_MAX_UPLOAD_BYTES` | `536870912` | The largest body of a `POST /v1/files` upload in bytes. The limit applies to the full multipart body. |
| `STARPORT_SERVER_REQUEST_TIMEOUT` | `60s` | The time limit of one request. A streaming chat or Responses request stops this limit when the stream starts. |

The `413` message gives the body size when the client sends a `Content-Length` header. Without the header, the message gives only the limit. The file upload limit has its own `413` message. Refer to [Files](files.md).

## Guardrails

A guardrail checks the text of a chat completion request on both families and of a `/v1/responses` request. It checks the prompt before the provider call and the reply after it. It reads text parts only. Guardrails are off until `STARPORT_GUARDRAILS_CHECKS` names a check.

| Check | Effect |
| --- | --- |
| `pii` | Finds email addresses, phone numbers, card numbers, and US social security numbers. In `redact` mode (the default), it replaces each one with `[redacted-email]`, `[redacted-phone]`, `[redacted-card]`, or `[redacted-ssn]`. In `refuse` mode, it refuses the text. |
| `moderation` | Sends the text to a moderation model. It refuses a category score at or above the threshold. |

```dotenv
STARPORT_GUARDRAILS_CHECKS=pii,moderation
STARPORT_GUARDRAILS_PII_MODE=redact
STARPORT_GUARDRAILS_MODERATION_MODEL=<provider>/<moderation-model>
STARPORT_GUARDRAILS_MODERATION_THRESHOLD=0.5
```

`STARPORT_GUARDRAILS_MODERATION_THRESHOLDS` sets one threshold for each category, as comma-separated `<category>=<score>` pairs, for example `violence=0.8,self-harm=0.2`. The moderation model gives each category a score from 0 to 1. A category threshold of `0` refuses each text, because each score is at or above 0. A check that cannot run refuses the text. The moderation model must be a callable offering. The moderation call uses the account and the gateway API key of the checked request.

A refusal returns `400` with the type `guardrail_refusal`. In a stream, Starport checks the reply in windows of 8 KiB. A refusal in a stream stops the stream. On the OpenAI family, the `[DONE]` line does not come. On the OpenRouter family, one last chunk holds the error.

The usage record of a checked request usually has `guardrail_verdict` (`allow`, `redact`, or `refuse`). A provider failure after the prompt check writes no verdict. When the usage backlog is full, Starport drops the record and logs `usage capture backlog is full`. When the store write fails, Starport logs `usage record write failed`. Only a refused request also has `guardrail_check`, the name of the check that refused it, with `status_code` `400` and `error_class` `guardrail_refusal`. A recorded moderation call has its own usage record with the operation `moderations`. The request ID of that record is the request ID of the checked request with `-guardrail` at the end.

`GET /api/v1/admin/info` shows the configured checks in `guardrails.checks` and the PII mode in `guardrails.pii_mode`. This route needs the `admin` or `admin:read` scope.

### Verify a guardrail

**Audience:** an operator who turns on a guardrail, or a developer who tests a gateway with guardrails.

**Before you start:**

- The operator sets `STARPORT_GUARDRAILS_CHECKS=pii,moderation` and `STARPORT_GUARDRAILS_MODERATION_MODEL` to a model with the `moderations` operation, and then restarts the gateway.
- Set `STARPORT_URL` and `STARPORT_API_KEY`. The key needs the `chat:write` and `activity:read` scopes.
- The examples use synthetic data only.

**Steps:**

1. Set a chat model. Define a function that sends one chat request with its own request ID in the prompt, so that the response cache cannot answer. The function then reads the usage records of that request and of its moderation calls, and checks them. The second argument is the verdict that the record must show: `allow`, `redact`, or `refuse`:

   ```bash
   MODEL="<provider>/<model>"
   read_activity() {
     for attempt in 1 2 3 4 5 6 7 8 9 10; do
       curl --fail-with-body -sS -o activity.json \
         -H "Authorization: Bearer $STARPORT_API_KEY" \
         "$STARPORT_URL/api/v1/activity?request_id=$1" || { cat activity.json; echo; return 1; }
       jq -e '.data | length > 0' activity.json > /dev/null && break
       sleep 1
     done
     jq -c '.data[] | {request_id, operation, guardrail_verdict, guardrail_check, status_code, error_class}' activity.json
     jq -e '.data | length > 0' activity.json > /dev/null || { echo "FAIL: no usage record for $1"; return 1; }
   }
   send_checked() {
     REQUEST_ID="guardrail-$(date +%s)-$RANDOM"
     jq -n --arg model "$MODEL" --arg text "$1 Check $REQUEST_ID." \
       '{model: $model, messages: [{role: "user", content: $text}]}' > guardrail.json
     CODE=$(curl -sS -o reply.json -w '%{http_code}' \
       -H "Authorization: Bearer $STARPORT_API_KEY" \
       -H "Content-Type: application/json" \
       -H "X-Request-Id: $REQUEST_ID" \
       -d @guardrail.json \
       "$STARPORT_URL/v1/chat/completions") || return 1
     echo "HTTP $CODE"
     cat reply.json; echo
     if [ "$2" = refuse ]; then
       [ "$CODE" = 400 ] && jq -e '.error.type == "guardrail_refusal"' reply.json > /dev/null ||
         { echo "FAIL: the request was not refused by a guardrail"; return 1; }
     elif [ "$CODE" != 200 ]; then
       echo "FAIL: the request failed. The guardrail fields prove nothing."
       return 1
     fi
     read_activity "$REQUEST_ID" || return 1
     jq -e --arg verdict "$2" '.data[0] | .guardrail_verdict == $verdict and
       if $verdict == "refuse" then .guardrail_check != null and .status_code == 400 and .error_class == "guardrail_refusal"
       else .guardrail_check == null end' activity.json || return 1
     if [ "$2" = allow ]; then
       read_activity "$REQUEST_ID-guardrail" && jq -e 'all(.data[]; .operation == "moderations")' activity.json
     fi
   }
   ```

   Starport writes a usage record in the background after the response. The function reads the activity up to 10 times, with 1 second between reads, until the record is there. The function prints `true` for each check that passes. It prints `false` or a `FAIL` line, and returns a nonzero status, when the status, the verdict, or a record is not as expected.

2. Send a prompt with a synthetic email address:

   ```bash
   send_checked "Repeat this text: contact jane@example.com" redact
   ```

   In `refuse` mode, use `refuse` as the second argument.

3. Send a prompt with no personal data:

   ```bash
   send_checked "Name three colors." allow
   ```

4. Optional: prove a moderation refusal. The operator sets `STARPORT_GUARDRAILS_MODERATION_THRESHOLDS=violence=0` and restarts the gateway. Then send the prompt of step 3 again:

   ```bash
   send_checked "Name three colors." refuse
   ```

   `violence` is a category of the OpenAI moderation models. For another moderation model, use a category name that its response has. Refer to [Moderation](embeddings-and-ranking.md#moderation). Remove the setting after the test.

**Expected result:**

- Step 2 with the default `redact` mode: `HTTP 200`. The provider gets `[redacted-email]` in place of the address, so the reply cannot repeat the address. The record with your request ID shows `"guardrail_verdict": "redact"` and `"guardrail_check": null`.
- Step 3: `HTTP 200`. The record with your request ID shows `"guardrail_verdict": "allow"`. One record or more with the request ID that ends in `-guardrail` show `"operation": "moderations"`. These are the moderation calls for the prompt and the reply.
- Step 4: `HTTP 400` with the type `guardrail_refusal` and a message such as `guardrail moderation refused the request: moderation category violence scored 0.00 at threshold 0.00`. The record with your request ID shows `"guardrail_verdict": "refuse"`, `"guardrail_check": "moderation"`, `"status_code": 400`, and `"error_class": "guardrail_refusal"`. No provider gets the chat request.

In `refuse` mode, step 2 returns `HTTP 400`:

```json
{
  "error": {
    "message": "guardrail pii refused the request: personal identifiers found: email",
    "type": "guardrail_refusal"
  }
}
```

**If it fails:**

- A record without a verdict: read its `status_code` first. A provider failure after the prompt check writes no verdict. If the status is `200`, ask the operator to read `guardrails.checks` in `GET /api/v1/admin/info`, and to restart the gateway after a change.
- No record with your request ID after 10 reads: the gateway did not write the record. Make sure that the key has the `activity:read` scope, and look in the gateway log for a usage record message with your request ID.
- No record that ends in `-guardrail`: one of these causes applies. An earlier check in `STARPORT_GUARDRAILS_CHECKS` refused the text, the `moderation` check is not on, or Starport did not store the record. A refusal stops the checks that come after it. Look in the gateway log for the two usage messages above.
- A `400` refusal for each request, with `check could not evaluate` in the message, means that the moderation model cannot run. Make sure that the moderation model is in the model list and that a provider credential can pay for it. Refer to [Moderation](embeddings-and-ranking.md#moderation) to call the model directly.

**Related settings:** `STARPORT_GUARDRAILS_CHECKS`, `STARPORT_GUARDRAILS_PII_MODE`, `STARPORT_GUARDRAILS_MODERATION_MODEL`, `STARPORT_GUARDRAILS_MODERATION_THRESHOLD`, `STARPORT_GUARDRAILS_MODERATION_THRESHOLDS`.

## Limitations

- A listed model can still fail at the provider. The model list does not test provider credentials.
- Some routes are only in one family. Refer to [Routes that do not exist](surfaces.md#routes-that-do-not-exist).
