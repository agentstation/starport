---
title: API compatibility
area: api-compatibility
order: 0
summary: Connect OpenAI and OpenRouter clients to Starport, and learn the routes, request shapes, errors, and limits of each API family.
---

This area is for a developer who connects a client or an SDK to a Starport gateway. Starport serves two API families on one listener.

## Two API families

| Family | Base URL | Error body |
| --- | --- | --- |
| OpenAI | `http://<gateway-host>:7827/v1` | OpenAI error object |
| OpenRouter | `http://<gateway-host>:7827/api/v1` | OpenRouter error object on the client routes |

An SDK sends a gateway API key in the `Authorization: Bearer` header. A provider credential is not a gateway API key, and Starport refuses it. A console session and a gateway with authentication disabled do not need a key. Refer to [How a caller authenticates](surfaces.md#how-a-caller-authenticates).

## Catalog and callable models

A model can be in the Starmap catalog and still not be callable. The model routes list only the models that this gateway can route for your key. Use a model ID from that list in a request.

## Topics in this area

1. [Supported API surfaces](surfaces.md): the routes of each family, their scopes, authentication, and the model lists.
2. [Connect an SDK](sdks.md): base URLs, the tested SDK versions, SDK examples, and streaming.
3. [Routing and presets](routing-and-presets.md): provider preferences, the price cap, and stored presets with revisions.
4. [Embeddings, reranking, and moderation](embeddings-and-ranking.md): vectors, ranked documents, and moderation verdicts.
5. [Images and audio](media.md): image and audio routes, and image and audio parts in chat.
6. [Files](files.md): upload, read, attach, and delete stored files.
7. [Document parsing](document-parsing.md): the `file-parser` plugin and its two engines.
8. [Batches](batches.md): run a JSONL file of requests in the background.
9. [Video jobs](video-jobs.md): submit, poll, download, and reconcile video jobs.
10. [Errors and limits](errors-and-limits.md): error bodies, status codes, rate limits, budgets, request limits, and guardrails.
