---
title: Routing and presets
area: api-compatibility
order: 3
summary: Control which provider serves a request with OpenRouter provider preferences and a price cap, and store request settings as presets with revisions.
---

A model can have more than one provider offering. Starport selects the offering for each request. Provider preferences change that selection for one request. A preset stores request settings, including provider preferences, under a name.

## Provider preferences

The OpenRouter `provider` object works on `POST /api/v1/chat/completions` and `POST /api/v1/rerank`. The OpenAI family has no `provider` field. To set provider preferences on `/v1`, use a [preset](#presets).

| Field | Effect in Starport |
| --- | --- |
| `order` | Try these providers first, in this order. |
| `only` | Use only these providers. |
| `ignore` | Do not use these providers. |
| `allow_fallbacks` | With a nonempty `order` list, `false` removes each provider that is not in `order`. Starport can still move from one provider in `order` to the next one. Without `order`, `false` has no effect. The default is `true`. |
| `sort` | Order the routes by `price`, `latency`, `throughput`, or `spread`. `throughput` uses the measured latency. `spread` is a Starport extension. It balances traffic across the routes whose ranking values are near the best. |
| `max_price.prompt`, `max_price.completion` | Do not use a route with a higher price, in USD for each million tokens. |

Use the provider IDs from the `offerings[].provider` field of `GET /api/v1/models`.

Starport accepts `require_parameters`, `data_collection`, `zdr`, `quantizations`, `experimental`, `max_price.image`, and `max_price.request`, but it does not enforce them. When a request uses one of these fields, the response has the `X-Starport-Unenforced-Provider-Fields` header. The header lists the fields that Starport did not enforce.

A `sort` value that is not in the list gets `400` with `provider.sort "<value>" is not supported`. A `max_price` key that is not in the list gets `400` with `max_price key "<key>" is not supported`.

The `:free` suffix on a model ID, such as `<provider>/<model>:free`, lets Starport use only an offering that has a catalog price of zero. The suffix works on both API families. When the suffix refuses each route that meets the other conditions of the request, Starport returns `400` with the type `invalid_request_error`, the param `model`, and a message that contains `no offering of the :free variant has a known zero price`. The message does not name an offering. A zero-price offering is within each price cap, so when the request also has a `max_price` cap, Starport returns this refusal and not the price cap refusal. When no route of the model is available, whatever its price, Starport returns `503`.

### Set a price cap

**Audience:** a developer who limits the price of each request.

**Before you start:** Set `STARPORT_URL` and `STARPORT_API_KEY`. Refer to [Connect an SDK](sdks.md#set-the-gateway-address-and-key). The key needs the `chat:write` and `models:read` scopes. Find the prices of each offering in the `offerings[].pricing` field of `GET /api/v1/models/{model}`. The route takes the model ID as one path segment, so encode the slash in the ID as `%2F`:

```bash
MODEL="<provider>/<model>"
curl --fail-with-body \
  -H "Authorization: Bearer $STARPORT_API_KEY" \
  -o model.json "$STARPORT_URL/api/v1/models/$(jq -rn --arg m "$MODEL" '$m | @uri')" \
  && jq '.offerings[] | {provider, pricing}' model.json
```

The catalog gives the price of one token as a string. A cap is the price of one million tokens. Select an offering that a provider credential can pay for.

**Steps:**

1. Set the caps a little above the two prices of that offering for one million tokens. Then send a request with the caps and a sort order. The block prints the provider that served the request and `true`. It prints `false` or an error, and returns a nonzero status, when the request fails:

   ```bash
   OFFERING_PROVIDER="<provider-of-the-offering>"
   PROMPT_CAP=$(jq -er --arg p "$OFFERING_PROVIDER" '.offerings[] | select(.provider == $p) | .pricing.prompt | tonumber * 1000000 * 1.01' model.json) &&
   COMPLETION_CAP=$(jq -er --arg p "$OFFERING_PROVIDER" '.offerings[] | select(.provider == $p) | .pricing.completion | tonumber * 1000000 * 1.01' model.json) &&
   echo "Caps: prompt $PROMPT_CAP, completion $COMPLETION_CAP" &&
   curl --fail-with-body -sS -o capped.json \
     -H "Authorization: Bearer $STARPORT_API_KEY" \
     -H "Content-Type: application/json" \
     -d "{\"model\":\"$MODEL\",\"messages\":[{\"role\":\"user\",\"content\":\"Hello\"}],\"provider\":{\"sort\":\"price\",\"max_price\":{\"prompt\":$PROMPT_CAP,\"completion\":$COMPLETION_CAP}}}" \
     "$STARPORT_URL/api/v1/chat/completions" &&
   jq -e '.provider, (.choices[0].message.content != null)' capped.json
   ```

2. Send the request again with a cap that is lower than the price of each offering, for example `{"prompt":0.000001,"completion":0.000001}`.

**Expected result:** Step 1 returns a chat completion when a callable offering has prices at or below both caps. The `provider` field of the response names the provider that served it. Step 2 returns `400` with the type `invalid_request_error`, the param `provider.max_price`, and a message that contains `no offering is within the request price cap` and names the prompt or completion price. The message does not name an offering. Starport returns this refusal only when the cap is the only condition that refused a route of the model. This result is derived from the code.

**If it fails:** A `400` error names the field that Starport refused. If step 1 returns `400` with the param `provider.max_price`, no route of the model is within both caps. Raise the caps to the prices of an offering that a provider credential can pay for. If step 1 returns `503`, Starport has no available route for the model, whatever the cap. If step 2 returns a completion, compare the cap with the offering prices again. The cap is for one million tokens.

**Related settings:** None. The prices come from the catalog.

## Presets

A preset is a stored set of request settings. The gateway keeps one list of presets for the deployment. Each authenticated caller can read each preset. A key with the `presets:write` scope can change them.

A preset `config` can hold these fields: `model`, `models`, `system`, `temperature`, `top_p`, `presence_penalty`, `frequency_penalty`, `max_tokens`, `seed`, `stop`, and `provider`. The preset `provider` object has `order`, `only`, `ignore`, `allow_fallbacks`, `sort`, `max_prompt_price_per_1m`, and `max_completion_price_per_1m`. Starport refuses a field that is not in this list.

The name must match `^[a-zA-Z0-9_-]+$` and have no more than 255 characters.

### Use a preset

Put `@preset/<name>` in the `model` field to use the newest revision. Put `@preset/<name>@<revision>` in the `model` field to use one revision. The OpenRouter family also reads the `preset` body field.

```json
{
  "model": "@preset/<name>",
  "messages": [{ "role": "user", "content": "Hello" }]
}
```

A preset works on chat completions in both families and on `POST /v1/responses`. A field in the request wins over the same field in the preset. The preset `system` prompt applies only when the request has no system message. An unknown preset or revision gets `404` with the type `not_found_error` and the message `preset not found: "<selector>"`.

### Revisions

Each change to a preset makes a new revision. Starport keeps the old revisions.

| Request | Body | Result |
| --- | --- | --- |
| `POST /api/v1/presets` | `name`, `description`, `config` | `201`, revision 1 |
| `PUT /api/v1/presets/{name}` | `description`, `config`, and `revision`, the newest revision that you read | `200`, a new revision |
| `POST /api/v1/presets/{name}/rollback` | `to_revision`, the revision to copy, and `revision`, the newest revision that you read | `200`, a new revision with the config of `to_revision` |
| `GET /api/v1/presets/{name}/history` | None. The optional `limit` query has a default of 100. | `{"data": [...]}`, newest first |
| `DELETE /api/v1/presets/{name}` | None. The optional `revision` query checks the newest revision. | `204`. Starport removes each revision. |

A preset record has `name`, `description`, `config`, `revision`, `created_at`, and `updated_at`. If the `revision` value is not the newest revision, the request gets `409` with `Preset revision conflict`. Read the preset again and send the new revision number.

### Create, update, and roll back a preset

**Audience:** a developer who stores request settings for a team.

**Before you start:** Set `STARPORT_URL` and `STARPORT_API_KEY`. The key needs the `presets:write` and `chat:write` scopes.

**Steps:**

1. Create the preset:

   ```bash
   curl --fail-with-body \
     -H "Authorization: Bearer $STARPORT_API_KEY" \
     -H "Content-Type: application/json" \
     -d '{"name":"support","config":{"model":"<provider>/<model>","temperature":0.2,"system":"Answer in one sentence."}}' \
     "$STARPORT_URL/api/v1/presets"
   ```

2. Update the preset. Send revision 1, the revision that step 1 returned:

   ```bash
   curl --fail-with-body -X PUT \
     -H "Authorization: Bearer $STARPORT_API_KEY" \
     -H "Content-Type: application/json" \
     -d '{"revision":1,"config":{"model":"<provider>/<model>","temperature":0.7,"system":"Answer in one sentence."}}' \
     "$STARPORT_URL/api/v1/presets/support"
   ```

3. Send a chat request that uses revision 1:

   ```bash
   curl --fail-with-body \
     -H "Authorization: Bearer $STARPORT_API_KEY" \
     -H "Content-Type: application/json" \
     -d '{"model":"@preset/support@1","messages":[{"role":"user","content":"What is a gateway?"}]}' \
     "$STARPORT_URL/v1/chat/completions"
   ```

4. Roll back to revision 1. Send revision 2, the newest revision:

   ```bash
   curl --fail-with-body \
     -H "Authorization: Bearer $STARPORT_API_KEY" \
     -H "Content-Type: application/json" \
     -d '{"to_revision":1,"revision":2}' \
     "$STARPORT_URL/api/v1/presets/support/rollback"
   ```

5. Read the history:

   ```bash
   curl --fail-with-body \
     -H "Authorization: Bearer $STARPORT_API_KEY" \
     -o history.json "$STARPORT_URL/api/v1/presets/support/history" \
     && jq '.data[] | {revision, temperature: .config.temperature}' history.json
   ```

**Expected result:** Step 1 returns `201` with `"revision": 1`. Step 2 returns `"revision": 2`. Step 3 returns a chat completion. Step 4 returns `"revision": 3` with `"temperature": 0.2`. Step 5 lists revisions 3, 2, and 1, newest first.

**If it fails:** `409` with `Preset revision conflict` means that another change made a newer revision. Read the preset with `GET /api/v1/presets/support` and send its `revision` value. `400` with `Update requires the expected revision` means that the body has no `revision` field. `400` with `Rollback requires to_revision` means that the body has no `to_revision` field.

**Related settings:** None.
