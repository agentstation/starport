---
title: Files and paths
area: configure
order: 3
summary: Find the default configuration, data, state, and cache directories on each platform, and inspect each managed file.
---

Starport keeps its files in four root directories. Each platform has its own defaults, and each root has an override.

## Default roots

| Root | Linux | macOS | Windows |
| --- | --- | --- | --- |
| Configuration | `~/.config/starport` | `~/Library/Application Support/starport/config` | `%AppData%\starport` |
| Data | `~/.local/share/starport` | `~/Library/Application Support/starport/data` | `%LocalAppData%\starport\data` |
| State | `~/.local/state/starport` | `~/Library/Application Support/starport/state` | `%LocalAppData%\starport\state` |
| Cache | `~/.cache/starport` | `~/Library/Caches/starport` | `%LocalAppData%\starport\cache` |

On Linux, Starport uses `XDG_CONFIG_HOME`, `XDG_DATA_HOME`, `XDG_STATE_HOME`, and `XDG_CACHE_HOME` when the environment defines them. Each XDG value must be an absolute path. Other operating systems need explicit roots.

On macOS, the `config` directory keeps the configuration file and its journals separate from the `data` and `state` directories.

## Root overrides

| Setting | Effect |
| --- | --- |
| `STARPORT_HOME` | Puts the four roots under one directory: `config`, `data`, `state`, and `cache` |
| `STARPORT_CONFIG_DIR` | Sets the configuration root |
| `STARPORT_DATA_DIR` | Sets the data root |
| `STARPORT_STATE_ROOT` | Sets the state root |
| `STARPORT_CACHE_DIR` | Sets the cache root |

A specific root setting wins over `STARPORT_HOME`.

## Files under the roots

| Item | Location |
| --- | --- |
| Configuration file | `<config>/config.env` |
| Badger directory | `<data>/badger` |
| SQLite file | `<data>/sqlite/starport.db` |
| Uploaded files | `<data>/files` |
| Local admin token | `<data>/local-admin-token.json` |
| Embedded baseline export | `<data>/catalog/baseline` |
| Catalog runtime | `<state>/catalog/runtime/<instance>` |
| Source caches | `<cache>/models.dev` and `<cache>/sources/models.dev-git` |

A local console save writes the journal `.starport-config-operations.json` next to the configuration file. SQLite also writes `-wal`, `-shm`, and `-journal` files next to its database file.

## Identity settings

`STARPORT_DEPLOYMENT_ID` defaults to `local`. `STARPORT_INSTANCE_ID` defaults to `default`. The instance ID selects the catalog runtime directory. Give each process its own instance ID and state directory.

## Inspect the paths

**Audience:** an operator who must find or back up a file.

**Before you start:** Use the same environment and configuration file as the service.

**Steps:**

1. Print each managed path:

   ```bash
   starport config paths
   ```

2. Print the file roles, the selected backends, and the access rules:

   ```bash
   starport config paths --files
   ```

3. Add bounded file system metadata:

   ```bash
   starport config paths --inspect --json
   ```

**Expected result:** The first command prints one labeled line for each location. On a default macOS installation, the output starts like this example:

```text
Configuration directory: /Users/<user>/Library/Application Support/starport/config
Configuration file: /Users/<user>/Library/Application Support/starport/config/config.env
Data directory: /Users/<user>/Library/Application Support/starport/data
```

**Verification:** The output shows `Deployment: local` and `Instance: default` for a default installation. The last lines report the scheduler identity that the catalog runtime directory retains. Before the first `starport serve`, the status is `absent`.

**If it fails:** A relative path stops the command. Set an absolute path or `STARPORT_RELATIVE_PATH_BASE=config`.

**Related settings:** `STARPORT_HOME`, `STARPORT_CONFIG_FILE`, `STARPORT_CATALOG_STATE_DIR`, `STARPORT_CONFIG_ACCESS`.

## What the inspection does

`starport config paths` reads the configuration. It creates no directory and opens no database. To report the scheduler identity, it reads the ownership record and the instance seed in the catalog runtime directory. It takes no lock, so you can run it while the gateway runs. The `--json` report puts the identity in `scheduler_identity`, with `status`, `identity`, `origin`, and `error`. A failed identity read sets the status to `unavailable` and does not stop the command. [Move the catalog runtime directory](../storage/migration.md#move-the-catalog-runtime-directory) tells you what each status means for a move.

The `--inspect` flag reads file metadata only. It reads no file contents, takes no lock, and changes no file. The default scan limit is 10,000 entries. Set `--max-entries` to change it.

The `--files` report marks a shared store as `kv`, `sql`, or `blobs` and shows no connection credentials. Accepted catalog generations use the selected KV backend.

## Locations of earlier releases

Earlier releases kept data in other directories. Before an upgrade, run this command:

```bash
starport config paths --legacy --json
```

On macOS, `starport dev` and `starport serve` can move the earlier `starport/config.env` to the current default.
The current configuration directory must be absent. The old file must save the master key and use the default local stores.
If an earlier catalog runtime exists, Starport verifies its ownership and moves it to the current runtime path.
The current runtime path must be absent. A restart resumes an interrupted move.

Starport keeps a private copy of the original file in `<data>/.starport-path-upgrade/original.env`.
Startup stops if paths conflict or if the previous catalog runtime lacks an ownership record.
Use `starport config paths --json` to see the selected paths. Before startup, `legacy-default` identifies an earlier path.

If startup stops because the earlier catalog runtime has no ownership record, move the runtime with the `starport migrate runtime` commands. The `--identity` value is the `STARPORT_SCHEDULER_IDENTITY` value of the earlier configuration. If that configuration does not set it, select a new, stable value. Without an ownership record, the commands cannot verify the identity, and the result shows `identity_verified` as `false`. Save the value in the configuration file as the procedure tells you. Refer to [Move the catalog runtime directory](../storage/migration.md#move-the-catalog-runtime-directory).

An earlier release can keep a provider observation without the record of how acquisition got it. The current catalog does not use such an observation. Keep a private copy of it before you remove it from the runtime. The next acquisition writes an observation that the catalog can use.

Refer to [Upgrade and shut down](../operate-starport/upgrades.md) for the full upgrade procedure.

## The catalog workspace

`STARPORT_CATALOG_WORKSPACE_PATH` names a directory of catalog files that an operator writes and reviews. Starmap reads it as a local source. It has this layout:

```text
<workspace>/
  providers.yaml
  providers/<provider-id>/models/<model>.yaml
  providers/<provider-id>/logo.svg
  authors/<author>/models/<slug>.yaml
```

`providers.yaml` names each provider. Each provider model file holds the exact provider model ID. Each author model file holds the canonical model identity. A provider model file links to it with `model: author/slug`.

The catalog state directory, `STARPORT_CATALOG_STATE_DIR`, holds the state of the catalog runtime: the layer store, the seed of the instance identity, and the source discovery record. Obey these rules:

- Use a state directory that is not the workspace.
- Keep the state directory on a local disk, not on a shared volume.
- Give each process its own state directory. Two processes that share one seed get the same instance identity, and the runtime lease then cannot keep them apart.

```bash
export STARPORT_CATALOG_WORKSPACE_PATH="/srv/starport/catalog"
export STARPORT_CATALOG_STATE_DIR="/var/lib/starport/catalog-state"
```
