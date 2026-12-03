---
title: Inspect the catalog
area: start
order: 1
summary: Search the embedded catalog without a credential, install the agent skill, and separate catalog membership from a callable offering.
---

The catalog tells you which models and offerings Starport knows. It does not tell you that a provider will accept your request. This topic finds the routable models of the embedded generation without a credential or a running gateway. [Check the model list and a callable offering](local-persistent.md#check-the-model-list-and-a-callable-offering) answers the second question after you start a gateway.

## Two questions about a model

**Catalog membership:** Is the model in the accepted catalog generation? On a running gateway, the [discovery route](../catalog-lifecycle/discovery.md#the-discovery-route) answers this question for the models that your gateway API key can see. The `starport models` commands and the model lists of a gateway show only the models that have a route. Refer to [Membership and routability](../catalog-lifecycle/routability.md).

**Callable offering:** Will a provider accept a request for this model with the credential that Starport resolves? Only a provider request answers this question.

A model can be in the catalog and still fail at the provider. Some causes are a missing credential, an account without access to the model, a quota limit, or a billing problem.

## Search the embedded catalog

**Audience:** a developer who wants to find a model ID before a gateway runs.

**Before you start:** [Install Starport](local-persistent.md#install-starport). You do not need a provider credential or network access.

**Steps:**

1. Search by ID, name, or author:

   ```bash
   starport models search gpt-4o-mini
   ```

2. Show the full record of one model:

   ```bash
   starport models show openai/gpt-4o-mini --json
   ```

**Expected result:** The search prints one line for each match and a count. The `show` command prints the model record and a list of offerings.

The `show` output has an `offerings` array. Each offering names a provider and an availability value:

```json
{
  "provider": "openai",
  "provider_model_id": "gpt-4o-mini",
  "availability": "unknown",
  "lifecycle": "unknown"
}
```

The value `unknown` is correct for an embedded catalog. The command sends no provider request, so it cannot know whether a provider accepts your credential.

**If it fails:** If the search finds no match, try a shorter term or the provider prefix, for example `openai/`.

**Related settings:** none. These commands read only the embedded generation.

## Install the agent skill

**Audience:** a developer who uses a coding agent that reads skills from a shared skills root.

**Before you start:** [Install Starport](local-persistent.md#install-starport). You do not need a provider credential or network access.

**Steps:**

1. Install the skill that the binary embeds:

   ```bash
   starport agent setup
   ```

   The command writes the skill to `$AGENTS_HOME/skills/starport/SKILL.md`. When `AGENTS_HOME` is not set, it writes to `~/.agents/skills/starport/SKILL.md`. Add `--dir "<skills-root>"` to select another skills root.

2. Make sure that the installed file exists:

   ```bash
   head -n 3 "${AGENTS_HOME:-$HOME/.agents}/skills/starport/SKILL.md"
   ```

**Expected result:** The command prints `Installed the starport skill:` and the file path. The file starts with front matter that has the line `name: starport`.

**If it fails:** If your agent reads skills from another directory, run `starport agent setup --dir "<skills-root>"`. To read the skill without an installation, run `starport agent setup --print`.

**Related settings:** `AGENTS_HOME`. The command replaces an older copy, so run it again after you upgrade Starport.

## Next steps

- Start a gateway and send a first request. Refer to [Run a persistent local gateway](local-persistent.md).
- Read which offerings a gateway can route. Refer to [Membership and routability](../catalog-lifecycle/routability.md).
- Read what the model lists and the discovery route include. Refer to [Discovery compared with the model lists](../catalog-lifecycle/discovery.md#discovery-compared-with-the-model-lists).
