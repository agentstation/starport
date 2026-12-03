---
title: Configure
area: configure
order: 0
summary: Set configuration values, resolve provider credentials, find each file and directory, and manage settings from the console.
---

This area is for an operator who sets or changes the settings of a gateway. It explains where Starport reads each value and which source wins.

## Pages in this area

Read the pages in this order:

1. [Configuration sources and precedence](precedence.md): the sources of a value, their order, and shared catalog settings.
2. [Secret references and secret managers](secret-references.md): read an environment credential from a secret manager, a file, or a named variable.
3. [Files and paths](paths.md): the default directories and files on each platform.
4. [Manage configuration from the console](console-management.md): the configuration page of the console and the checks that a save runs.
5. [Provider credentials](provider-credentials.md): environment, shared, and BYOK credentials, and the order in which Starport uses them.
6. [HTTPS and browser clients](tls-and-cors.md): serve HTTPS and allow a browser application on another origin.

Two reference pages come from the code of the release:

- [Settings reference](../generated/settings.md): each setting with its default.
- [File reference](../generated/files.md): each managed file and directory on each platform.

## Inspect the configuration

| Command | What it reads |
| --- | --- |
| `starport config show` | The values from the environment and the configuration file of this process, with secrets redacted |
| `starport config validate` | The same local input that `starport serve` loads. It exits with status 0 when the input is valid. |
| `starport config effective` | Each catalog setting with its authority and origin. Under shared management, it also reads the shared revision. |
| `starport config paths` | The configuration, storage, and catalog paths |

`show` and `validate` do not read the shared revision. Under shared management, use `starport config effective` to check the catalog settings that the deployment uses.
