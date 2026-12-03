---
title: Connect an SDK
area: api-compatibility
order: 2
summary: Point an OpenAI or OpenRouter SDK at Starport with a base URL and a gateway API key, stream a reply, and find the SDK versions that the repository tests.
---

An SDK connects to Starport when you change two values: the base URL and the API key. Keep the request and response types of the SDK.

## Set the gateway address and key

| SDK family | Base URL |
| --- | --- |
| OpenAI SDKs | `http://<gateway-host>:7827/v1` |
| OpenRouter SDKs | `http://<gateway-host>:7827/api/v1` |

The API key is a Starport gateway API key. It is not a provider credential. The examples in this area read the gateway address from `STARPORT_URL` and the key from `STARPORT_API_KEY`. Do not write a key into source code.

```bash
export STARPORT_URL='http://<gateway-host>:7827'
export STARPORT_API_KEY='<gateway-api-key>'
```

If `starport dev` prints a different `URL:` line, use that address for `STARPORT_URL`.

## Tested SDK versions

The repository smoke test runs these SDKs against a gateway with a test provider. A CI job runs it.

| SDK | Version | Route that the test sends |
| --- | --- | --- |
| OpenAI Python, `openai` | `3.6.0` | `POST /v1/responses`, with and without streaming |
| OpenRouter Python, `openrouter` | `1.1.38` | `POST /api/v1/chat/completions` |
| OpenRouter TypeScript, `@openrouter/sdk` | `1.2.18` | `POST /api/v1/chat/completions` |
| OpenRouter Go, `github.com/OpenRouterTeam/go-sdk` | `v0.7.32` | `POST /api/v1/chat/completions` |

The repository records no tested version of the OpenAI TypeScript SDK. Other versions can work, but the repository does not test them.

## Select a callable model

A model in the catalog is not always callable. Before you write a client, list the models that this gateway can route for your key:

```bash
curl --fail-with-body \
  -H "Authorization: Bearer $STARPORT_API_KEY" \
  "$STARPORT_URL/v1/models"
```

Use an `id` from the response in place of `<provider>/<model>` in the examples. A model that is in the catalog but not in this list fails. Refer to [Supported API surfaces](surfaces.md#model-lists-and-the-catalog) for the rules that remove a model from the list.

## OpenAI Python

```python
import os

from openai import OpenAI

client = OpenAI(
    base_url=os.environ["STARPORT_URL"] + "/v1",
    api_key=os.environ["STARPORT_API_KEY"],
)

response = client.chat.completions.create(
    model="<provider>/<model>",
    messages=[{"role": "user", "content": "Hello"}],
)
print(response.choices[0].message.content)

result = client.responses.create(model="<provider>/<model>", input="Hello")
print(result.output_text)
```

## OpenAI TypeScript

```typescript
import OpenAI from "openai";

const client = new OpenAI({
  baseURL: `${process.env.STARPORT_URL}/v1`,
  apiKey: process.env.STARPORT_API_KEY,
});

const response = await client.chat.completions.create({
  model: "<provider>/<model>",
  messages: [{ role: "user", content: "Hello" }],
});
console.log(response.choices[0].message.content);
```

## OpenRouter TypeScript

```typescript
import { OpenRouter } from "@openrouter/sdk";

const client = new OpenRouter({
  apiKey: process.env.STARPORT_API_KEY,
  serverURL: `${process.env.STARPORT_URL}/api/v1`,
});

const response = await client.chat.send({
  chatRequest: {
    model: "<provider>/<model>",
    messages: [{ role: "user", content: "Hello" }],
    stream: false,
  },
});
console.log(response.choices[0].message.content);
```

## OpenRouter Python

```python
import os

from openrouter import OpenRouter

with OpenRouter(
    api_key=os.environ["STARPORT_API_KEY"],
    server_url=os.environ["STARPORT_URL"] + "/api/v1",
) as client:
    response = client.chat.send(
        model="<provider>/<model>",
        messages=[{"role": "user", "content": "Hello"}],
        stream=False,
    )
    print(response.choices[0].message.content)
```

## Streaming

Set `"stream": true` to get the reply as server-sent events. Both families stream chat completions. The OpenAI family also streams responses.

| Route | Event format | Last event |
| --- | --- | --- |
| `POST /v1/chat/completions` and `POST /api/v1/chat/completions` | `data: <chunk>` lines. Each chunk has `"object": "chat.completion.chunk"` and `choices[].delta`. | `data: [DONE]` |
| `POST /v1/responses` | `event: <type>` and `data: <event>` line pairs, for example `response.output_text.delta` | `event: response.completed` or `event: response.incomplete`. A failure ends with `event: response.failed`. There is no `[DONE]` line. |

For chat completions, Starport reads the first event from the provider before it writes the response headers. Thus an error before the first event keeps its HTTP status and error body.

For `/v1/responses`, Starport writes the response headers when the provider stream opens, before the first event. Only an error before the provider stream opens keeps its HTTP status and error body. After that, a failure ends the stream with a `response.failed` event. Its `response.status` is `failed`, and its `response.error` has the code `server_error` and a message without provider details. If the failure occurs before the first event, the stream ends with an `error` event that has the same code and message. Each failure event has the next `sequence_number`. Treat a Responses stream that ends without `response.completed` or `response.incomplete` as failed.

When the stream starts, `STARPORT_SERVER_REQUEST_TIMEOUT` stops. A long stream does not get a `504` error.

**Audience:** a developer who adds streaming to a client.

**Before you start:** Set `STARPORT_URL` and `STARPORT_API_KEY`. The key needs the `chat:write` scope.

**Steps:**

1. Send a streaming chat request. Add `stream_options.include_usage` to get token usage in the last chunk.

   ```bash
   curl --no-buffer --fail-with-body \
     -H "Authorization: Bearer $STARPORT_API_KEY" \
     -H "Content-Type: application/json" \
     -d '{"model":"<provider>/<model>","stream":true,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":"Count to three"}]}' \
     "$STARPORT_URL/api/v1/chat/completions"
   ```

2. Send a streaming Responses request:

   ```bash
   curl --no-buffer --fail-with-body \
     -H "Authorization: Bearer $STARPORT_API_KEY" \
     -H "Content-Type: application/json" \
     -d '{"model":"<provider>/<model>","stream":true,"input":"Count to three"}' \
     "$STARPORT_URL/v1/responses"
   ```

**Expected result:** The chat stream prints `data:` lines with `delta.content` text. A chunk near the end has a `finish_reason` value and, with `include_usage`, a `usage` object. The last line is `data: [DONE]`. The Responses stream prints `event: response.output_text.delta` events and ends with `event: response.completed`. The repository smoke test checks these events.

**If it fails:** A reply that arrives in one block can come from a proxy that buffers the response. Connect to the gateway directly. A provider failure after the stream starts ends the stream early. On the OpenAI family, the `[DONE]` line does not come. On the OpenRouter family, one last chunk holds an `error` object.

**Related settings:** `STARPORT_SERVER_REQUEST_TIMEOUT`, `STARPORT_CACHE_CHAT_ENABLED`.

## Verify the connection

**Audience:** a developer who connects an SDK for the first time.

**Before you start:** Get a gateway API key with the `chat:write` and `models:read` scopes. Refer to [Keys and roles](../start/keys-and-roles.md).

**Steps:**

1. Export `STARPORT_URL` and `STARPORT_API_KEY`.
2. List the models with the `curl` command in this topic.
3. Run one of the examples with a model ID from the list. Use a prompt that you did not send before.

**Expected result:** The SDK prints the text of the model reply.

**Verification:** The response names the model. A response with the `X-Cache: HIT` header came from the gateway response cache, not from the provider. Send a new prompt to make a provider call. A key with the `activity:read` scope can find the request in `GET /api/v1/activity`.

**If it fails:** Read the message of the error.

- `401` with `Missing API key`, `Invalid API key`, or `API key has expired`: the gateway API key is the problem. Export a valid key.
- `401` with `Provider credentials are not configured.`: the gateway accepted your key, but the gateway has no provider credential for the model. Ask the operator to add a provider credential, or select a model of another provider.
- `401`, `402`, or `429` with a provider message: the provider refused the request. Refer to [Errors and limits](errors-and-limits.md#status-codes).
- `403` with `Insufficient API key scope`: the key has no scope for the route.
- A model error: select a model ID from the model list again.

**Related settings:** `STARPORT_SERVER_PORT`, `STARPORT_SERVER_HOST`.
