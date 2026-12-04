---
title: Supported API surfaces
area: api-compatibility
order: 1
summary: Find each OpenAI and OpenRouter route that Starport serves, the scope that each route needs, how a caller authenticates, and the routes that each family does not have.
---

Starport serves an OpenAI family under `/v1` and an OpenRouter family under `/api/v1`. Both families use the same gateway API keys, routing, budgets, and catalog. This topic is the route list of this area. The other topics in this area give the request and response of each feature.

## How a caller authenticates

An SDK sends a gateway API key in the `Authorization: Bearer` header. Starport also reads the key from an `Authorization` header without `Bearer`, and from the `X-API-Key` header. Starport does not read a key from the query string.

Two other callers do not send a gateway API key:

- A console session. The console reaches the gateway with a signed cookie. Refer to [Keys and roles](../start/keys-and-roles.md#console-sessions).
- An anonymous caller. When the operator sets the authentication mode to `disabled`, each request gets an anonymous identity. In this mode, Starport does not read a key. By default, the anonymous identity has each account scope and does not have `admin`. `STARPORT_SECURITY_UNAUTHENTICATED_SCOPES` replaces the default list. A list that names `admin` opens the admin plane to each caller, so name only the scopes that each caller can have. Starport removes `scim` from the list. Refer to [Authentication modes](../operate-starport/authentication.md#authentication-modes).

In the tables, "Any caller" means a caller that passes authentication, with any scope.

## OpenAI family

| Route | Scope | Topic |
| --- | --- | --- |
| `POST /v1/chat/completions` | `chat:write` | [Connect an SDK](sdks.md) |
| `POST /v1/responses` | `chat:write` | [Connect an SDK](sdks.md) |
| `POST /v1/embeddings` | `chat:write` or `embeddings:write` | [Embeddings, reranking, and moderation](embeddings-and-ranking.md) |
| `POST /v1/rerank` | `rerank:write` | [Embeddings, reranking, and moderation](embeddings-and-ranking.md) |
| `POST /v1/moderations` | `moderations:write` | [Embeddings, reranking, and moderation](embeddings-and-ranking.md) |
| `POST /v1/images/generations`, `POST /v1/images/edits` | `images:write` | [Images and audio](media.md) |
| `POST /v1/audio/speech`, `/audio/transcriptions`, `/audio/translations` | `audio:write` | [Images and audio](media.md) |
| `/v1/videos`: submit, list, get, content, cancel, reconcile | `videos:write` | [Video jobs](video-jobs.md) |
| `/v1/files`: upload and delete | `files:write` | [Files](files.md) |
| `/v1/files`: list, get, and content | `files:read` | [Files](files.md) |
| `/v1/batches`: create, list, get, cancel | `batches:write` | [Batches](batches.md) |
| `GET /v1/models`, `GET /v1/models/{model}` | `models:read` | This topic |

## OpenRouter family

| Route | Scope | Topic |
| --- | --- | --- |
| `POST /api/v1/chat/completions` | `chat:write` | [Connect an SDK](sdks.md) |
| `POST /api/v1/embeddings` | `chat:write` or `embeddings:write` | [Embeddings, reranking, and moderation](embeddings-and-ranking.md) |
| `POST /api/v1/rerank` | `rerank:write` | [Embeddings, reranking, and moderation](embeddings-and-ranking.md) |
| `POST /api/v1/images` | `images:write` | [Images and audio](media.md) |
| `POST /api/v1/audio/speech`, `/audio/transcriptions` | `audio:write` | [Images and audio](media.md) |
| `/api/v1/videos`: submit, list, get, content, cancel, reconcile | `videos:write` | [Video jobs](video-jobs.md) |
| `GET /api/v1/models`, `/models/{model}`, `/models/{model}/endpoints` | `models:read` | This topic |
| `GET /api/v1/providers`, `/authors`, `/authors/{author}` | `models:read` | This topic |
| `GET /api/v1/catalog`, `/catalog/discovery`, `/catalog/changes` | `models:read` | This topic |
| `/api/v1/presets`: list, get, and history | Any caller | [Routing and presets](routing-and-presets.md) |
| `/api/v1/presets`: create, update, rollback, and delete | `presets:write` | [Routing and presets](routing-and-presets.md) |
| `GET /api/v1/auth/access` | Any caller | |
| `GET /api/v1/activity`, `/activity/export` | `activity:read` | |
| `GET /api/v1/accounts/{account_id}/usage/providers` | `activity:read` or `admin` | |
| `/api/v1/accounts/{account_id}/byok`: list and get | `provider_keys:read` or `admin` | |
| `/api/v1/accounts/{account_id}/byok`: put, delete, and validate | `provider_keys:write` or `admin` | |
| `/api/v1/providers/{provider}/credentials` | `admin` | |

## Admin routes

| Route | Scope |
| --- | --- |
| `GET /api/v1/admin/info`, `GET /api/v1/admin/catalog/status` | `admin` or `admin:read` |
| Each other `GET` route under `/api/v1/admin`, except the video reconciliation routes | `admin` or `admin:read` |
| Each `POST`, `PUT`, and `DELETE` route under `/api/v1/admin`, except `PUT /api/v1/admin/auth/mode` | `admin` |
| `/api/v1/admin/accounts/{account_id}/videos/{video_id}/reconciliation` and its `corrections` routes, both reads and writes | `admin` |
| `PUT /api/v1/admin/auth/mode` | A local check. Refer to [Authentication modes](../operate-starport/authentication.md#authentication-modes). |

An `admin:read` key reads the admin plane and changes nothing. A write with an `admin:read` key gets `403` with `Admin access required: this role reads the admin plane and changes nothing`. The video reconciliation reads are an exception: they need `admin`. Refer to [Video jobs](video-jobs.md#reconcile-an-unconfirmed-job).

## Routes without authentication

`GET /api/v1/auth/mode`, `GET /api/v1/logos/{kind}/{id}.svg`, `GET /health/live`, and `GET /health/ready` need no key. Use `/health/ready` before you send traffic to a new gateway. Each other route in this topic needs an authenticated caller.

## Routes that do not exist

- Neither family has a `/messages` route. Use chat completions or responses.
- The OpenRouter family has no image edit, audio translation, moderation, file, or batch route. Use the OpenAI family for these.
- The OpenRouter family has no responses route. Use `POST /v1/responses`.
- The OpenAI family has no provider, author, catalog, preset, or activity route.

## Model lists and the catalog

`/v1/models` and `/api/v1/models` list the models that have at least one route for your key. They are smaller than the catalog for three reasons:

- Route planning drops an offering that it cannot route. For example, the offering has no ready adapter or no price.
- Route planning also drops an offering that the provider status withholds now.
- The catalog disclosure policy of the key and the account can hide a model.

The model list does not test a provider credential. A listed model can still fail when the gateway has no provider credential for it, or when the provider refuses the credential. Refer to [Discovery compared with the model lists](../catalog-lifecycle/discovery.md#discovery-compared-with-the-model-lists) for each reason, and to [Routability](../catalog-lifecycle/routability.md) for the exclusion values.

Example: the catalog contains `<provider>/<model>`, but the catalog has no price for it. The model is a catalog member. It is not in `/api/v1/models`, and a request for it fails.

`/v1/models` gives only `id`, `object`, `created`, and `owned_by`. `/api/v1/models` also gives `architecture.input_modalities`, `architecture.output_modalities`, `pricing`, and an `offerings` list. Each offering has an `operations` list, such as `chat-completions`, `embeddings`, `rerank`, or `images-generations`. Use the operations to find a model for a route.

`GET /v1/models/{model}` and `GET /api/v1/models/{model}` accept a canonical model ID or an exact provider offering name, such as `<provider>/<provider-model>`. Encode each slash in the name as `%2F`. An offering name returns the canonical model that the offering serves, so the `id` in the response is the canonical ID. When the disclosure policy of the key and the account does not permit that offering, the route returns `404`, also when another offering makes the canonical model visible.

`GET /api/v1/catalog/discovery` shows the wider catalog view. Its readiness value is always `unknown` in this release.

The model, provider, author, `/catalog`, and `/catalog/changes` routes send `Cache-Control: no-store`. When the gateway has no usable catalog snapshot, these routes return `503` with `The catalog is not available.` and `Retry-After: 30`.

### Prove a provider call

A `200` response to a chat request does not always prove that the provider accepted the request. The gateway response cache can answer a chat request again. A cached response has the `X-Cache: HIT` header.

To prove a provider call, send a prompt that you did not send before. The block prints `PASS` when the status is `200` and the response has no `X-Cache: HIT` header. It prints `FAIL` and returns a nonzero status for each other result:

```bash
rm -f headers.txt
curl --fail --silent --show-error --dump-header headers.txt --output /dev/null \
  -H "Authorization: Bearer $STARPORT_API_KEY" \
  -H "Content-Type: application/json" \
  -d "{\"model\":\"<provider>/<model>\",\"messages\":[{\"role\":\"user\",\"content\":\"Say hello at $(date +%s)\"}]}" \
  "$STARPORT_URL/v1/chat/completions" \
  && grep -i -E '^HTTP|^x-cache' headers.txt \
  && awk 'NR == 1 { exit $2 != 200 }' headers.txt \
  && ! grep -qi '^x-cache: hit' headers.txt \
  && echo "PASS: the provider answered" || { echo "FAIL: no provider call is proven"; false; }
```

Expected result: the status line is `200`, `X-Cache` is `MISS` or absent, and the block prints `PASS: the provider answered`. Refer to [Caches](../storage/caches.md#response-headers) for the cache headers.
