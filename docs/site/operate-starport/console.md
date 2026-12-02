---
title: Use the console
area: operate-starport
order: 4
summary: Find the console pages, search with the command palette, and compare two to four models on one prompt.
---

The console is the web interface of the gateway at the root path `/`. Each page has its own path, for example `/chat` or `/models`. This topic names its pages, tells you how to search with the command palette, and tells you how to compare models side by side. To open the console, refer to [Opening the console](authentication.md#opening-the-console).

## Console pages

The sidebar has these groups.

| Group | Pages |
| --- | --- |
| None | Overview, Chat |
| Catalog | Models, Providers, Authors |
| Account | API keys, Files, Jobs, Documents, Presets, Usage |
| Gateway | Accounts, Members, Teams, Audit log, Settings |
| None | Docs |

## Command palette

The command palette searches pages, actions, models, providers, authors, gateway API keys, and these documents. To open it, push `Cmd+K` on macOS or `Ctrl+K` on other systems, or select **Search** in the sidebar. Type a word, and then push `Enter` on a result to open it.

## Compare models

A comparison sends one prompt to two, three, or four models at the same time and shows the answers side by side.

**Audience:** An operator or a developer who selects a model for a task.

**Before you start:**

- Open a console session.
- Make sure that the gateway can route to each model that you want to compare.

**Steps:**

1. Open Chat.
2. Select **Compare models** in the composer. The empty page says: "Pick two to four models, then send one prompt to race them side by side. Comparisons stay on this page and are not saved."
3. Select two to four models.
4. Type one prompt and send it.
5. To continue the conversation with one model, select **Continue with this model** in its column.
6. To stop the comparison, select **Exit compare**.

You can also start a comparison from a model page. Select **Compare** on the page of a model in the catalog. The console opens Chat in compare mode with that model selected.

**Expected result:** Each model has one column. Each successful column shows its answer, the model, the serving provider as "via `<provider>`", and the statistics that are available: tokens per second, the time to the first token, the latency, the token counts, the cost, and the cache status. A column does not show a statistic that is not available.

**Verification:** Send the prompt `Say hi` to two models. Each successful column shows an answer and the available statistics. A column shows a cost only when the catalog has a price for the model and the response reports token counts.

**If it fails:**

- File attachments are not available in compare mode. Exit compare mode to attach a file.
- If a column shows an error, the request to that model failed. The other columns are not affected. A model that is not in the catalog for your account gives `model is not in the catalog`.
- Comparisons are not saved. A reload of the page removes them.

**Related settings:**

- The access rules of your account limit the models that you can compare. Refer to [Accounts, teams, and budgets](accounts-and-teams.md).
