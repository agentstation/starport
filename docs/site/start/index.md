---
title: Start
area: start
order: 0
summary: Run a first Starport gateway, issue gateway API keys, and inspect the catalog.
---

This area is for a developer or an operator who runs Starport for the first time. The topics follow one path: install Starport, inspect the catalog, run a gateway, issue keys, and prepare a team deployment.

## The first path

Read the pages in this order:

1. [Install Starport](local-persistent.md#install-starport): install the binary. Each later topic needs it.
2. [Inspect the catalog](first-catalog-inspection.md): read the embedded catalog without a credential.
3. [Run a persistent local gateway](local-persistent.md): run `starport dev`. The gateway keeps its keys, usage records, and uploaded files on one machine between runs.
4. [Keys and roles](keys-and-roles.md): issue a gateway API key for each client.
5. [Run a scratch development gateway](temporary-development.md): run a gateway that keeps nothing after it stops.

For a team, create the first key in configured storage with `starport auth bootstrap --name "<key-name>"`. Refer to [Production form of initialization](local-persistent.md#production-form-of-initialization).

## Run a gateway that keeps nothing

`starport dev --ephemeral` runs a scratch gateway. It keeps its key-value and relational records in memory. It keeps uploaded files and catalog state in scratch directories, and removes them when it stops. Refer to [Run a scratch development gateway](temporary-development.md).

Both gateways read the same catalog and serve the same routes. The difference is the lifetime of the data.

## Two kinds of credential

A gateway API key authenticates a client to Starport. A provider credential pays a provider. The two are not interchangeable. The topics in this area keep them separate in every example.

## Command-line reference

The binary describes each command:

| Command | Result |
| --- | --- |
| `starport help`, or `starport help "<command>"` | The commands, or the flags of one command |
| `starport "<command>" --help` | The flags of one command |
| `starport completion bash` | A completion script. The shells are `bash`, `zsh`, `fish`, and `pwsh`. |
| `starport man` | The `starport(1)` manual page |
| `starport docs export "<directory>"` | This documentation as static files that open with no network |

To load completion in each new zsh shell, add these lines to `~/.zshrc`. The script needs the zsh completion system, so `compinit` must run first:

```bash
autoload -Uz compinit
compinit
source <(starport completion zsh)
```

To read the manual page:

```bash
starport man > starport.1
man ./starport.1
```
