---
title: Embeddings, reranking, and moderation
area: api-compatibility
order: 4
summary: Get embedding vectors, rank documents against a query, and get moderation verdicts, with the scope, model selection, request, and response of each route.
---

These routes send text to a model and return numbers, not a chat reply. Each route needs a model whose offering serves the operation of the route.

## Find a model for an operation

`GET /api/v1/models` lists the operations of each offering in `offerings[].operations`. This route needs a gateway API key with the `models:read` scope. Use the operation of the route:

| Route | Operation |
| --- | --- |
| `POST /v1/embeddings`, `POST /api/v1/embeddings` | `embeddings` |
| `POST /v1/rerank`, `POST /api/v1/rerank` | `rerank` |
| `POST /v1/moderations` | `moderations` |

```bash
curl --fail-with-body -o models.json \
  -H "Authorization: Bearer $STARPORT_API_KEY" \
  "$STARPORT_URL/api/v1/models" \
  && jq -r '.data[] | select(any(.offerings[]?.operations[]?; . == "embeddings")) | .id' models.json
```

Change `embeddings` to `rerank` or `moderations` to find a model for the other routes. A model without the operation gets `400` with `param` set to `model`. The `/v1/models` list has no operations.

## Embeddings

Both families serve embeddings. The key needs the `embeddings:write` or the `chat:write` scope.

| Request field | Value |
| --- | --- |
| `model` | Required. A model ID with the `embeddings` operation. |
| `input` | Required. A string, a list of strings, a list of token IDs, or a list of token ID lists. A token ID is a whole number. |
| `dimensions` | Optional. A whole number of 1 or more. The model must support it. |
| `encoding_format` | Optional. `float` or `base64`. |
| `user` | Optional. |

Starport always asks the provider for each vector as a list of numbers. With `encoding_format` set to `base64`, Starport writes each vector as a Base64 string of little-endian 32-bit floats, as the OpenAI API does. Otherwise, it writes each vector as a list of numbers. This rule also applies to a response from the cache and to a batch output line.

The embeddings cache is on by default. A repeated request can come from the cache. The response then has `X-Cache: HIT`. Refer to [Caches](../storage/caches.md).

**Audience:** a developer who adds embeddings to a client.

**Before you start:** Set `STARPORT_URL` and `STARPORT_API_KEY`. Refer to [Connect an SDK](sdks.md#set-the-gateway-address-and-key). The key needs the `embeddings:write` or `chat:write` scope, and `models:read` for the model lookup. Find a model ID with the `embeddings` operation.

**Steps:**

1. Send an embeddings request:

   ```bash
   curl --fail-with-body \
     -H "Authorization: Bearer $STARPORT_API_KEY" \
     -H "Content-Type: application/json" \
     -d '{"model":"<provider>/<embedding-model>","input":["first text","second text"]}' \
     -o embeddings.json "$STARPORT_URL/v1/embeddings" \
     && jq '{model, count: (.data | length), dims: (.data[0].embedding | length), usage}' embeddings.json
   ```

**Expected result:** `count` is `2`, one vector for each input. `dims` is the vector length of the model. The full response has this shape:

```json
{
  "object": "list",
  "data": [{ "object": "embedding", "index": 0, "embedding": [0.0123, -0.0456] }],
  "model": "<provider>/<embedding-model>",
  "usage": { "prompt_tokens": 4, "completion_tokens": 0, "total_tokens": 4 }
}
```

The `/api/v1/embeddings` response also has a `provider` field.

**If it fails:** `400` with `param` set to `model` means that the model has no `embeddings` operation. Find another model.

**Related settings:** `STARPORT_CACHE_EMBEDDINGS_ENABLED`.

## Reranking

Reranking gives each document a relevance score for a query, and sorts the documents by score. Both families serve reranking. The key needs the `rerank:write` scope. The `chat:write` scope does not allow reranking.

| Request field | OpenAI family | OpenRouter family |
| --- | --- | --- |
| `model`, `query` | Required | Required |
| `documents` | Required. A list of strings. | Required. A list of strings or `{"type":"text","text":"..."}` objects. |
| `top_n` | Optional. Return this number of results. | Optional |
| `return_documents` | Optional. `true` adds the document text to each result. | Not accepted. Each result has the document text. |
| `max_tokens_per_doc` | Optional | Optional |
| `provider` | Not accepted | Optional. Refer to [Provider preferences](routing-and-presets.md#provider-preferences). |

An offering can have a `max_documents` value in `GET /api/v1/models`. If the list is longer, Starport tries another offering of the model. Starport checks the spend budget before it calls the provider. The rerank route has no cache.

**Audience:** a developer who ranks search results.

**Before you start:** Set `STARPORT_URL` and `STARPORT_API_KEY`. The key needs the `rerank:write` scope, and `models:read` for the model lookup. Find a model ID with the `rerank` operation.

**Steps:**

1. Send a rerank request to the OpenAI family:

   ```bash
   curl --fail-with-body \
     -H "Authorization: Bearer $STARPORT_API_KEY" \
     -H "Content-Type: application/json" \
     -d '{"model":"<provider>/<rerank-model>","query":"capital of France","documents":["Berlin is in Germany.","Paris is the capital of France."],"top_n":2,"return_documents":true}' \
     "$STARPORT_URL/v1/rerank"
   ```

2. Send the same request to the OpenRouter family. Remove `return_documents`:

   ```bash
   curl --fail-with-body \
     -H "Authorization: Bearer $STARPORT_API_KEY" \
     -H "Content-Type: application/json" \
     -d '{"model":"<provider>/<rerank-model>","query":"capital of France","documents":["Berlin is in Germany.","Paris is the capital of France."],"top_n":2}' \
     "$STARPORT_URL/api/v1/rerank"
   ```

**Expected result:** The first result has `"index": 1`, the Paris document, and the highest `relevance_score`. The response shapes are derived from the code. The OpenAI family returns:

```json
{
  "object": "list",
  "model": "<provider>/<rerank-model>",
  "results": [
    { "index": 1, "relevance_score": 0.98, "document": "Paris is the capital of France." },
    { "index": 0, "relevance_score": 0.02, "document": "Berlin is in Germany." }
  ],
  "usage": { "search_units": 1 }
}
```

The OpenRouter family returns `model`, `provider`, `results`, and `usage`. Its `usage` can hold `search_units`, `total_tokens`, and `cost` in USD. The provider bills search units or tokens, so `usage` holds the value that the provider reports. The activity record of the request has `search_units`.

**If it fails:** `403` with `Insufficient API key scope` means that the key has no `rerank:write` scope. `402` means that the spend budget cannot pay for the request.

**Related settings:** None.

## Moderation

`POST /v1/moderations` classifies text and returns a verdict. Only the OpenAI family has this route. The key needs the `moderations:write` scope. The moderation route has no cache.

The request has `model` and `input`. The `input` value is a string or a list of strings. The response has one result for each input:

```json
{
  "id": "<id>",
  "model": "<provider>/<moderation-model>",
  "results": [
    {
      "flagged": false,
      "categories": { "harassment": false },
      "category_scores": { "harassment": 0.0012 }
    }
  ]
}
```

The category names and scores come from the provider. This shape is derived from the code.

**Audience:** a developer who checks text before it uses the text, or an operator who tests the model of the `moderation` guardrail.

**Before you start:** Set `STARPORT_URL` and `STARPORT_API_KEY`. The key needs the `moderations:write` scope, and `models:read` for the model lookup. Find a model ID with the `moderations` operation.

**Steps:**

1. Send a moderation request:

   ```bash
   curl --fail-with-body \
     -H "Authorization: Bearer $STARPORT_API_KEY" \
     -H "Content-Type: application/json" \
     -d '{"model":"<provider>/<moderation-model>","input":["Have a good day."]}' \
     -o moderation.json "$STARPORT_URL/v1/moderations" \
     && jq '.results[] | {flagged, top: (.category_scores | to_entries | max_by(.value))}' moderation.json
   ```

**Expected result:** `flagged` is `false` for the example text. `top` shows the category with the highest score.

**If it fails:** `404` with `The requested endpoint does not exist` means that you sent the request to `/api/v1/moderations`. Use `/v1/moderations`.

**Related settings:** `STARPORT_GUARDRAILS_MODERATION_MODEL`. The `moderation` guardrail calls the same kind of model. Refer to [Guardrails](errors-and-limits.md#guardrails).
