---
title: Recover without a console session
area: troubleshoot
order: 1
summary: Find the state of a gateway and recover it with health checks, CLI commands, logs, and these pages when the console is not available.
---

This topic is for an operator who cannot open a console session. Each step uses a health route, a CLI command on the gateway host, the logs, or a repository procedure.

## Health checks

Two health routes answer without a credential. They need no gateway API key and no console session.

| Route | Question that it answers | Response |
| --- | --- | --- |
| `GET /health/live` | Does the process run? | `200` with `"status": "ok"`. |
| `GET /health/ready` | Can the gateway serve requests now? | `200` with `"status": "ok"`, or `503` with `"status": "not_ready"` and `Retry-After: 1`. |

The readiness check reads only process memory. It does not send a request to storage or to a provider. A ready gateway does not prove that a caller key, an account permission, or a budget is valid.

```bash
curl -sS -i "<gateway-url>/health/live"
curl -sS -i "<gateway-url>/health/ready"
```

## CLI inspection commands

Run these commands on the gateway host with the same configuration as the gateway. Each command reads state. It does not change the deployment.

| Command | Result |
| --- | --- |
| `starport doctor --json` | Read-only startup checks. Add `--probe` to open configured storage in read-only mode. |
| `starport config show --json` | The local configuration input with secrets redacted. It does not read the shared configuration revision. |
| `starport config validate --json` | The validation result of the local configuration input. It does not read the shared configuration revision. |
| `starport config effective --json` | Each catalog setting with its authority, origin, and revision. This command reads the shared configuration revision. The report does not include the permission clock settings. |
| `starport config paths --files --inspect --json` | The files and directories that the configuration uses, with their state. |
| `starport auth status --json` | The age, generation, and exposure of the local admin token. |

## Local admin token and the console

The local admin token is a file on the gateway host. It is not a gateway API key, and no account owns it. Use it to open the console from the host.

- `starport ui` makes a one-time launch link and opens it in a browser.
- `starport ui --no-open` prints the launch link. Use it on a host without a browser.
- `starport auth url --copy` copies a one-time launch link to the clipboard.

The console session uses a cookie. You do not paste a gateway API key into the browser. For token rotation, refer to [Authentication](../operate-starport/authentication.md).

## Logs and request IDs

By default, Starport writes logs as JSON lines to standard error (`stderr`), not to `stdout`. The logging settings below can select another output. Each request log line has a `request_id` field. Find the request ID of a failed request, and then search the logs for that value.

```bash
export REQUEST_ID="<request-id>"
export LOG_FILE="<log-file>"
grep "\"request_id\":\"$REQUEST_ID\"" "$LOG_FILE"
```

The log file is the file where your process manager keeps the standard error of the gateway. If you start the gateway in a shell, send standard error to a file, for example `starport serve 2>>starport.log`.

## Read these pages without a session

The gateway serves these pages at `<gateway-url>/docs/`. The pages need no session and no gateway API key. To read the pages when the gateway does not run, export them from the binary to a directory.

**Audience:** An operator who must read this documentation on a host with no running gateway or no network.

**Before you start:** Use a release binary. A binary that you build from source without the console build has no documentation pages.

**Steps:**

1. Export the pages to an empty directory:

   ```bash
   export DOCS_DIR="<directory>"
   starport docs export "$DOCS_DIR"
   ```

2. Open `index.html` in that directory with a browser.

**Expected result:** The command prints `Exported <count> files to <directory>` and a `Release:` line with the release of the binary. The directory contains `index.html`, `manifest.json`, and one directory for each area.

**If it fails:**

- `export directory <directory> is not empty`: select an empty directory, or add `--force` to replace the files that have the same path.
- `this build has no documentation site`: use a release binary.

**Related settings:** None. For more commands, refer to [Command-line reference](../start/index.md#command-line-reference).

## Coordinated recovery

To put a backup set into new, empty stores, follow [Restore a backup set](../storage/backup-and-restore.md#restore-a-backup-set). To open a closed shared deployment with its live stores, for example after a Valkey restart, follow [Adopt a populated deployment in place](../storage/backup-and-restore.md#adopt-a-populated-deployment-in-place). Each procedure keeps every writer fenced until activation and gateway readiness succeed. To continue an activation that ended without a reply, follow [Recover a lost activation reply](../storage/backup-and-restore.md#recover-a-lost-activation-reply).

## Recover a gateway

**Audience:** An operator with shell access to the gateway host.

**Before you start:**

- Get the gateway address and shell access to the host.
- Use the configuration that the gateway uses.
- Keep every recovery file. Do not delete a journal or a lock.

**Steps:**

1. Send `GET /health/live`. If it fails, start the process and read its first log lines.
2. Send `GET /health/ready`. Record the status and the `Retry-After` header.
3. Run `starport doctor --json` and record each failed check.
4. Run `starport config validate --json`. Correct each reported setting.
5. Run `starport ui` to open the console with the local admin token.
6. For a failed request, find its `request_id` in the logs.
7. For a restore or an adoption, follow the procedure in [Coordinated recovery](#coordinated-recovery).

**Expected result:** The live route and the ready route both return `200`. The console opens from the launch link.

**Verification:**

```bash
curl --fail-with-body -sS "<gateway-url>/health/ready" || echo "FAIL: the gateway is not ready"
```

```json
{"status":"ok","timestamp":"<time>","service":"<service>","version":"<release>"}
```

**If it fails:**

- If the ready route stays at `503`, read [Catalog failures](catalog-failures.md).
- If storage, disk, lease, or schema errors appear, read [Resource failures](resource-failures.md).
- If a command reports an unknown journal, read [Starmap state recovery and unrecognized journals](../operate-starmap/journals-and-recovery.md).

**Related settings:**

- `STARPORT_LOGGING_LEVEL` sets the log level. The default is `info`.
- `STARPORT_LOGGING_FORMAT` sets the log format: `json` or `text`. The default is `json`.
- `STARPORT_LOGGING_OUTPUT` sets the log output: `stderr`, `stdout`, or `file`. The default is `stderr`.
- `STARPORT_LOGGING_FILE_PATH` sets the log file when the output is `file`. Starport appends to the file and creates it with owner-only access. If the file does not open, Starport writes to `stderr` and logs a warning.
- Starport does not rotate the log file. It logs a startup warning that `STARPORT_LOGGING_MAX_SIZE`, `STARPORT_LOGGING_MAX_BACKUPS`, `STARPORT_LOGGING_MAX_AGE`, and `STARPORT_LOGGING_COMPRESS` have no effect.
- `STARPORT_SERVER_HOST` and `STARPORT_SERVER_PORT` set the listener. The defaults are `127.0.0.1` and `7827`.
