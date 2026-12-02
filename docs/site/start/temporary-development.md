---
title: Run a scratch development gateway
area: start
order: 4
summary: Start a gateway that keeps no data, and learn what it loses at shutdown and which settings it refuses.
---

`starport dev --ephemeral` starts a scratch gateway. It keeps its key-value and relational records in memory, and it keeps uploaded files and catalog state in scratch directories. Use it for a test that must leave no data, for example a client test or a recorded demonstration. This mode is target T7 in [Deployment recipes](../architecture/recipes.md#t7-ephemeral-development). Without `--ephemeral`, `starport dev` keeps its keys and data between runs. Refer to [Run a persistent local gateway](local-persistent.md).

## Start a scratch gateway

**Audience:** a developer who wants a scratch gateway for one session on a workstation.

**Before you start:**

- Install Starport. Refer to [Install Starport](local-persistent.md#install-starport).
- Set one environment credential, for example `OPENAI_API_KEY`.

**Steps:**

1. Remove persistent storage selectors from this shell:

   ```bash
   unset STARPORT_CATALOG_STATE_DIR STARPORT_FILES_BACKEND
   ```

2. Start the gateway:

   ```bash
   starport dev --ephemeral
   ```

3. Copy the gateway API key that the command prints.
4. Keep the terminal open while you use the gateway.

**Expected result:** The command prints a summary similar to this example:

```text
Starport development gateway
URL: http://127.0.0.1:7827
Authentication: required
Gateway API key (shown once): <generated-gateway-api-key>
Console (one-time launch link): http://127.0.0.1:7827/launch?lt=<ticket>
```

The URL uses port 7827, or a fallback port that `dev` prints. When port 7827 is busy, the line `Port 7827 is busy. Bound port 7373.` comes before the URL line. Use the printed URL in the commands on this page.

The console opens in a browser. The launch link is not a key. The gateway accepts the link one time and gives the browser a session. Add `--no-open` to print the link and keep the browser closed.

**Verification:** In a second terminal, set `STARPORT_URL` to the URL that `dev` printed. Then check readiness:

```bash
export STARPORT_URL="http://127.0.0.1:7827"
curl --fail "$STARPORT_URL/health/ready"
```

The `curl` command exits with status 0.

**If it fails:** Read the error. If the error names storage settings, remove those settings from the shell, or run `starport serve` with those settings. Refer to [Settings that development mode refuses](#settings-that-development-mode-refuses).

**Related settings:** `--no-auth`, `--no-open`, `STARPORT_SERVER_PORT`.

## What the gateway loses at shutdown

A scratch gateway uses in-memory Badger and in-memory SQLite. It puts uploaded files and catalog state in a private `starport-dev-` directory under the temporary directory of the operating system. It reads the process environment but not `config.env`. It writes no configuration file.

When the process stops, Starport removes these items:

- The gateway API keys, accounts, and console sessions.
- The usage records, request activity, and budgets.
- The uploaded files, batches, and presets.
- The catalog baseline and the runtime catalog state in the session scratch directories.

Environment credentials stay in the process environment. Starport does not store or delete them.

## Settings that development mode refuses

Ephemeral development mode checks the environment before it opens storage. If the environment holds a persistent storage selector, startup stops. These settings cause the refusal:

- KV selectors: `STARPORT_STORAGE_MODE`, `STARPORT_STORAGE_BADGER_PATH`, `STARPORT_STORAGE_VALKEY_URL`, `STARPORT_STORAGE_VALKEY_PASSWORD`, and `STARPORT_STORAGE_VALKEY_CLUSTER_MODE`. Other Valkey settings have no effect in this mode.
- SQL selectors: `STARPORT_STORAGE_SQL_MODE`, `STARPORT_STORAGE_SQL_SQLITE_PATH`, `STARPORT_STORAGE_SQL_POSTGRES_URL`, and `STARPORT_STORAGE_SQL_MYSQL_DSN`.
- File selectors: `STARPORT_FILES_BACKEND`, `STARPORT_FILES_PATH`, and the object store bucket, region, endpoint, prefix, access key ID, and secret access key settings (`STARPORT_FILES_OBJECT_STORE_BUCKET` and the others).
- Cache selectors: `STARPORT_CACHE_BACKEND`, `STARPORT_CACHE_URL`, `STARPORT_CACHE_ALLOW_INSECURE`, and `STARPORT_CACHE_CA_FILE`.
- Catalog selector: `STARPORT_CATALOG_STATE_DIR`.

The error names each setting that it found. It tells you to remove them or to use `starport serve` for persistent storage.

## Why persistent selectors fail

A persistent selector points at storage that must outlive the process. A scratch gateway requires isolated storage. It binds its catalog state and uploaded files to a session scratch directory that it owns. A persistent selector conflicts with that isolation. Starport stops before it opens any storage, so a scratch session never reads or writes persistent state.

## Scratch directory recovery

Each scratch session has a private `starport-dev-` directory under the temporary directory of the operating system. The directory contains `files/`, `catalog/`, and `cache/`. A record in `.starport-development/session.json` binds these directories to the session. The session holds the lock `.starport-development/session.lock` until it stops.

A normal stop removes the directory. A scratch gateway that stops abnormally can leave it. The next development run removes an abandoned directory when it has a valid ownership record and can get the lock. The run keeps these directories:

- The directories of live sessions.
- A directory whose files changed identity, or that holds unknown files or records.
- A directory from a start that failed before it wrote a complete ownership record.

Each start examines at most 16,384 temporary entries and 256 sessions. A scan that reaches a limit logs `scan_limited`.

**Audience:** A developer who sees a warning about preserved scratch directories.

**Steps:**

1. Read the directories that the warning names.
2. Make sure that no `starport dev` process uses them.
3. Copy any file that you want to keep.
4. Remove each directory.

**Expected result:** The next `starport dev --ephemeral` start logs no preserved directories.

## Move to a persistent gateway

A scratch gateway has no upgrade path to persistent state. To keep data, run `starport dev` without `--ephemeral`. The first run initializes the platform root and prints a new gateway API key. Refer to [Run a persistent local gateway](local-persistent.md).
