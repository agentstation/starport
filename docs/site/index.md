---
title: Documentation
area: home
order: 0
summary: Find the area that answers your question and send a first request to a local gateway.
---

Starport is a self-hosted LLM inference gateway in one binary. It serves the OpenAI-compatible API at `/v1` and the OpenRouter-compatible API at `/api/v1`, and Starmap supplies its provider and model facts.

## Areas of this site

Each area answers one kind of question. Start at the area that matches your task.

| Area | Use it to |
| --- | --- |
| [Start](start/index.md) | Run a first gateway, issue keys, and inspect the catalog. |
| [Choose an architecture](architecture/index.md) | Select a deployment target, a catalog topology, and storage. |
| [Configure](configure/index.md) | Set values, secret references, and paths. |
| [Catalog lifecycle](catalog-lifecycle/index.md) | Learn how a catalog generation becomes routable. |
| [Operate Starmap](operate-starmap/index.md) | Run a central Starmap server or an air-gapped mirror. |
| [Operate Starport](operate-starport/index.md) | Manage authentication, identity, fleets, and upgrades. |
| [Storage](storage/index.md) | Select backends, back up, restore, and tune caches. |
| [API compatibility](api-compatibility/index.md) | Connect SDKs and read errors and limits. |
| [Troubleshoot](troubleshoot/index.md) | Recover a gateway without a console session. |

## Version facts in the console

In the console, the documentation page header shows the facts of the build that made these pages. Compare them with your gateway before you follow a procedure.

- The Starport release identifies the binary that these pages describe.
- The Starmap version identifies the Starmap module that this release pins. That module reconciles catalog records into one canonical catalog.

Run `starport version` to see the release of an installed binary. If the release differs from the console header, read the pages for your release.

## Fastest path to a first request

This path uses a persistent development gateway. It keeps its keys and data between runs.

1. Install Starport. Refer to [Run a persistent local gateway](start/local-persistent.md#install-starport).
2. In the terminal that runs the gateway, export a provider credential. The example request uses an OpenAI model:

   ```bash
   export OPENAI_API_KEY="<your-openai-api-key>"
   ```

   For another provider, export its credential, and in step 5 use a model that this provider serves.
3. Run `starport dev` and keep the terminal open.
4. Save the gateway API key and the `URL:` value that the first run prints. When port 7827 is busy, `dev` binds another port and prints it.
5. In a second terminal, send a request:

```bash
export STARPORT_URL="http://127.0.0.1:7827"
export STARPORT_API_KEY="<printed-gateway-api-key>"
curl --fail-with-body \
  -H "Authorization: Bearer $STARPORT_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"openai/gpt-4o-mini","messages":[{"role":"user","content":"Hello"}]}' \
  "$STARPORT_URL/api/v1/chat/completions"
```

Replace the URL with the printed `URL:` value if it is different.

If the request fails with `401` and the message `Provider credentials are not configured.`, the gateway has no provider credential for the model. Stop the gateway, export the provider credential in the gateway terminal, and run `starport dev` again. The messages `Missing API key` and `Invalid API key` are about the gateway API key.

A model in the catalog is not always a callable offering. The request succeeds only when the gateway can call a provider with a usable credential. Refer to [Inspect the catalog](start/first-catalog-inspection.md) for the difference.

For the restart, the fallback port, and `starport serve`, read [Run a persistent local gateway](start/local-persistent.md). For a gateway that keeps nothing, read [Run a scratch development gateway](start/temporary-development.md).
