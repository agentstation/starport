---
title: Optional caches
area: storage
order: 4
summary: Turn the response, discovery, extraction, and semantic caches on or off, learn their lifetimes and memory limits, and fix a cache conflict in development mode.
---

Starport can keep copies of responses and lists to answer a repeated request without a provider call. Each cache is optional. A cache never holds durable state, and a cache loss never grants permission or skips a required budget check.

## Cache switches

`STARPORT_CACHE_ENABLED=false` turns off the response, discovery, extraction, and semantic caches. It does not turn off authorization, catalog snapshots, or budget admission. With the master switch on, these flags default to `true`:

| Setting | Cached result |
| --- | --- |
| `STARPORT_CACHE_CHAT_ENABLED` | Exact chat responses and completed streams |
| `STARPORT_CACHE_EMBEDDINGS_ENABLED` | Embedding responses |
| `STARPORT_CACHE_MODELS_ENABLED` | Model lists and model endpoints |
| `STARPORT_CACHE_PROVIDERS_ENABLED` | Provider lists |
| `STARPORT_CACHE_EXTRACTIONS_ENABLED` | Document extraction results |

Restart the gateway to apply a change. When you turn off the chat cache, the semantic cache also stops. When you turn off the extraction cache, a resent document can cause a second paid extraction.

## Lifetimes and memory limits

| Cache | Lifetime | Memory limit |
| --- | --- | --- |
| Responses in local memory | 1 hour | 256 MB. One entry is 1,024 KB or smaller. |
| Model metadata | 6 hours | 16 MB |

The process environment does not change these values in this release. Each gateway process has its own local memory cache.

## Shared response cache

Local memory is the default backend. To share response bytes between replicas, select a separate cache service:

```dotenv
STARPORT_CACHE_BACKEND=valkey
STARPORT_CACHE_URL=valkeys://cache.internal.example:6379
STARPORT_CACHE_CA_FILE=/etc/starport/certificates/cache-ca.pem
```

These rules apply:

- The cache service must be a different server from the durable KV store. A different database number on the same server does not isolate eviction.
- `STARPORT_CACHE_CA_FILE` needs a `valkeys://` or `rediss://` endpoint.
- A plaintext endpoint needs a loopback host or `STARPORT_CACHE_ALLOW_INSECURE=true`.
- With the local backend, a URL, a CA file, or the insecure flag stops startup.

The deployment ID scopes each shared entry. The discovery and extraction caches stay in local memory. When the chat and embedding caches are both off, Starport opens no connection to the cache service.

## Semantic cache

The semantic cache answers a close paraphrase of a cached chat request. It keeps vectors that point to exact cache entries. It keeps no response of its own. A match stays in one scope: the same account, catalog generation, model, sampling parameters, tools, and routing policy. Only the prompt text can be different.

```dotenv
STARPORT_SEMANTIC_CACHE_ENABLED=true
STARPORT_SEMANTIC_CACHE_MODEL=openai/text-embedding-3-small
STARPORT_SEMANTIC_CACHE_THRESHOLD=0.95
STARPORT_SEMANTIC_CACHE_MAX_ENTRIES=128
```

- The model must be a callable embedding offering. A model in the catalog without a usable credential or a price does not work.
- An enabled semantic cache without a model stops startup.
- The threshold is the minimum cosine similarity. It must be more than 0 and not more than 1. The default is `0.95`.
- The entry limit applies to each scope. The oldest vector goes first. The default is `128`.

Each request must also opt in with the `X-Semantic-Cache: true` header. Only a request that the exact cache can keep is eligible. Each lookup sends an embedding request through the routing of the account, and that request has its own usage record. An embedding or index failure does not stop the request. The gateway then sends the request to the provider.

**Check a paraphrase match.** Set `STARPORT_URL`, `STARPORT_API_KEY` (a gateway API key with the `chat:write` scope), and `MODEL` (a chat model). The check uses a new value in the `user` field. The `user` field is part of the scope, so the check uses a clean scope, and no vector from an earlier run can match. The check has three parts:

1. Send a question with the semantic opt-in. Starport stores its vector when the embedding request and the index write succeed.
2. Send the same question again without the opt-in, until the exact cache answers. Without the opt-in, only the exact cache can answer, so a hit proves that the exact cache kept the response.
3. Send a paraphrase with the opt-in.

```bash
ask() {
  curl --fail -sS -o /dev/null -D headers.txt \
    -H "Authorization: Bearer $STARPORT_API_KEY" \
    -H "Content-Type: application/json" \
    -H "X-Semantic-Cache: $2" \
    -d "{\"model\":\"$MODEL\",\"user\":\"$SCOPE\",\"messages\":[{\"role\":\"user\",\"content\":\"$1\"}]}" \
    "$STARPORT_URL/v1/chat/completions" &&
    grep -iE '^HTTP|^x-cache' headers.txt
}
SCOPE="check-$(date +%s)-$RANDOM"
RESULT="FAIL: the first request failed or did not go to the provider"
if ask "What is the capital city of France?" true && grep -qi '^x-cache: miss' headers.txt; then
  RESULT="FAIL: the exact cache did not keep the response"
  for attempt in 1 2 3 4 5; do
    sleep 1
    if ask "What is the capital city of France?" false > /dev/null && grep -qi '^x-cache: hit' headers.txt; then
      echo "Cached after $attempt tries"
      RESULT="FAIL: no semantic match"
      break
    fi
  done
fi
if [ "$RESULT" = "FAIL: no semantic match" ] && ask "What is the capital of France?" true &&
  grep -qi '^x-cache: hit' headers.txt && grep -qi '^x-cache-similarity:' headers.txt; then
  RESULT="PASS: semantic match"
fi
echo "$RESULT"
[ "$RESULT" = "PASS: semantic match" ]
```

**Expected result:** The first request prints a `200` status line and `X-Cache: MISS`. The loop prints `Cached after 1 tries` or a higher count. The paraphrase prints `X-Cache: HIT` and `X-Cache-Similarity` with a score at or above the threshold. It also prints `X-Cache-Age` when the entry is one second old or more. An exact hit has no `X-Cache-Similarity`, so this header proves the semantic match. Only then does the script print `PASS: semantic match` and return status 0. Each other result prints a `FAIL` line and returns a nonzero status.

**If it fails:**

- `FAIL: the first request failed or did not go to the provider`: the first request returned an error, or it shows `X-Cache: HIT` because the scope is not new. Run the check again. It makes a new scope.
- `FAIL: the exact cache did not keep the response`: the cache can delay or drop a write. Look in the gateway log for `failed to cache response`, and check the cache service. Run the check again with a new scope.
- `curl` prints `The requested URL returned error`: the request failed. Correct the request first.
- `FAIL: no semantic match` after `X-Cache: MISS`: Starport found no match. The score of the pair is below the threshold, or Starport stored no vector for the first request. Starport stores no vector when the embedding request fails or when the cache refuses the first write. Read the usage records of the embedding requests. Their request IDs end in `-semantic-cache`.

## Response headers

| Header | Meaning |
| --- | --- |
| `X-Cache: HIT` or `X-Cache: MISS` | The response came from a cache, or from the provider |
| `X-Cache-Age` | The age of the cached entry in seconds. A hit on an entry that is less than one second old does not have it. |
| `X-Cache-Similarity` | The cosine score of a semantic match. An exact hit does not have it. |

`X-Cache` describes the Starport response cache only. It does not describe provider prompt caching.

## Provider prompt caching

Provider prompt caching is a different feature. The provider keeps a part of the prompt and charges a different price for a later read of it. Starport sends the cache marker only to an offering that the Starmap catalog marks as prompt-cache capable. For another offering, Starport removes the marker from that provider attempt and sends the rest of the request without a change. Each fallback route gets its own check.

To mark a point, add `cache_control` with the type `ephemeral` to a text content part. Starport refuses each other type with a validation error.

```json
{
  "type": "text",
  "text": "A long reference text that many requests share.",
  "cache_control": { "type": "ephemeral" }
}
```

Starport can add cache cost headers to a response when all of these conditions are true: the request has a `cache_control` marker, the request does not stream, the response came from the provider and not from the Starport response cache, and the `text_chat` billing contract of the selected offering declares the cache class with a flat USD price that is effective now. Starport calculates each value from the token counts that the provider reported and the prices of the selected offering, with the `text_chat` valuation of the offering. The arithmetic is exact, and each value rounds upward to the next whole microUSD. When Starport cannot calculate a value, the response does not have that header. A price in another currency, a tiered price, or a price that is not effective yet gives no header. The values are in USD:

| Header | Value |
| --- | --- |
| `X-Cache-Write-Cost` | The cache write tokens that the provider reported, at the cache write price. It is present only when the billing contract declares `cache_write` with a price and the provider reported more than zero cache write tokens. |
| `X-Cache-Read-Cost` | The cached prompt tokens that the provider reported, at the cache read price. It is present only when the billing contract declares `cache_read` with a price and the provider reported a cached token count. |
| `X-Cache-Total-Cost` | The sum of the two exact values, rounded one time. It is present only when both of the other headers are present. |

The usage record of the request also shows the counts: `tokens.cache_read` is the count of prompt tokens that the provider read from its cache, and `tokens.cache_write` is the count that it wrote. The usage cost uses these counts.

**Check provider reuse.** Set `MODEL` to a model that the catalog marks as prompt-cache capable. The gateway API key needs the `chat:write` and `activity:read` scopes. Send two requests with the same marked prefix and a different question. Each question also contains the request ID. The exact response cache keys on the full request, so a request with a new question never gets a cached response, also when you run the check again. The check does not send `X-Semantic-Cache`, so the semantic cache does not answer. Read the minimum cacheable prompt length of the model in the documentation of your provider. The reference text has 600 lines, about 6,000 tokens. If the minimum is larger, increase the line count:

```bash
REFERENCE=$(for i in $(seq 1 600); do echo "Reference line $i of the shared policy text."; done)
ask_cached() {
  REQUEST_ID="prompt-cache-$(date +%s)-$RANDOM"
  jq -n --arg model "$MODEL" --arg reference "$REFERENCE" --arg question "$1 Check $REQUEST_ID." '{
    model: $model,
    messages: [
      {role: "system", content: [{type: "text", text: $reference, cache_control: {type: "ephemeral"}}]},
      {role: "user", content: $question}
    ]
  }' > prompt-cache.json
  curl --fail -sS -o /dev/null -D headers.txt \
    -H "Authorization: Bearer $STARPORT_API_KEY" \
    -H "Content-Type: application/json" \
    -H "X-Request-Id: $REQUEST_ID" \
    --data @prompt-cache.json \
    "$STARPORT_URL/v1/chat/completions" || return 1
  grep -iE '^HTTP|^x-cache' headers.txt
  if grep -qi '^x-cache: hit' headers.txt; then
    echo "FAIL: the Starport response cache answered $REQUEST_ID"
    return 1
  fi
  for attempt in 1 2 3 4 5 6 7 8 9 10; do
    curl --fail-with-body -sS -o activity.json \
      -H "Authorization: Bearer $STARPORT_API_KEY" \
      "$STARPORT_URL/api/v1/activity?request_id=$REQUEST_ID" || { cat activity.json; echo; return 1; }
    jq -e '.data | length > 0' activity.json > /dev/null && break
    sleep 1
  done
  jq -e --arg id "$REQUEST_ID" '.data[0].request_id == $id' activity.json > /dev/null || { echo "FAIL: no usage record for $REQUEST_ID"; return 1; }
  jq -c '.data[0] | {request_id, cache_status, input: .tokens.input, cache_read: .tokens.cache_read, cache_write: .tokens.cache_write}' activity.json
}
ask_cached "Summarize the reference text." &&
  ask_cached "Give the number of the last reference line." &&
  jq -e '.data[0].tokens.cache_read > 0' activity.json
```

Starport writes each usage record in the background after the response. The function reads the activity up to 10 times, with 1 second between reads, until the record is there. The function returns a nonzero status when the request fails, when the Starport response cache answers, or when the record does not come. The last line prints `true` when the second record shows `cache_read` more than zero. It prints `false` and returns a nonzero status when the provider did not reuse the prefix.

**Expected result:** Each request returns `HTTP 200`, and no request shows `X-Cache: HIT`. The second usage record shows `cache_read` more than zero, and the block prints `true`. When the catalog has a cache read price, the second response then has `X-Cache-Read-Cost` with a value more than zero. Some providers also show `cache_write` on the first record. When the catalog has a cache write price, that response then has `X-Cache-Write-Cost`. A response has `X-Cache-Total-Cost` only when it has both of the other headers.

**If it fails:**

- No cost headers: the catalog does not mark the offering as prompt-cache capable, it has no cache token price, or the provider reported no cache token counts.
- `FAIL: the Starport response cache answered`: Make sure that the question contains the request ID.
- The block prints `false`, and `cache_read` is `null` or `0` on the second record: the provider did not reuse the prefix. A provider can require a minimum prompt length, and a provider cache entry expires after some minutes. Send the second request again at once.
- `curl` prints `The requested URL returned error`: the request failed. Correct the request first.
- `FAIL: no usage record`: the gateway did not write the record. Look in the gateway log for a usage record message with your request ID.

## Cache-only cleanup

You can clear a response cache service without data loss. The next requests go to the providers again and cost money. A restart clears the local memory caches.

The cache root also holds source caches, such as `<cache>/models.dev` and `<cache>/sources/models.dev-git`. Only a permitted source acquisition can rebuild them. An offline gateway cannot rebuild them. Do not remove the catalog runtime directory or a journal to free space. They are not caches.

## Cache settings in development mode

`starport dev --ephemeral` refuses each cache selector in the environment: `STARPORT_CACHE_BACKEND` with each value, which includes `local`, `STARPORT_CACHE_URL`, `STARPORT_CACHE_ALLOW_INSECURE`, and `STARPORT_CACHE_CA_FILE`. The error starts with `development requires isolated storage` and names each conflicting setting.

**Correction.** Remove the named settings from the shell that starts `starport dev --ephemeral`. To use a shared cache, run `starport serve` with persistent settings. [Settings that development mode refuses](../start/temporary-development.md#settings-that-development-mode-refuses) lists each refused setting.
