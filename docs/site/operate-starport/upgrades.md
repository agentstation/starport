---
title: Upgrade and shut down
area: operate-starport
order: 8
summary: Stop a gateway safely, upgrade a single gateway with steps that you can verify, and keep the audit chain intact across the upgrade.
---

This topic covers graceful shutdown and an upgrade procedure that you can verify. For the request size and time limits, refer to [Request limits](../api-compatibility/errors-and-limits.md#request-limits).

`$STARPORT_URL` is the gateway address, for example `http://127.0.0.1:7827`. `$STARPORT_ADMIN_KEY` is an admin gateway API key. Refer to [Keys and roles](../start/keys-and-roles.md#use-an-admin-gateway-api-key).

## Graceful shutdown

`SIGINT` and `SIGTERM` start a graceful shutdown. Starport stops HTTP first. It then closes background work, the cache, the providers, and storage, in the reverse of the start order. `STARPORT_SERVER_SHUTDOWN_TIMEOUT` sets the time that shutdown waits for work to stop. The default is `30s`. Give the process manager a stop timeout longer than this value.

## Upgrade limits

The upgrade procedure below is for a single gateway with local storage. To upgrade a shared deployment, follow [Shared deployments of earlier releases](../storage/migration.md#shared-deployments-of-earlier-releases). That procedure is for a deployment of v1.3.0 or later. A shared deployment of v1.2.1 uses `starport upgrade`. Refer to [Upgrade a shared deployment of v1.2.1](../storage/migration.md#upgrade-a-shared-deployment-of-v121). A v1.2.0 source is not proved. A deployment of v1.1.0 or earlier has no upgrade path.

A new version can change a default path. Starport can move verified local paths on macOS. If the paths conflict, startup stops and preserves the old files. Refer to [Locations of earlier releases](../configure/paths.md#locations-of-earlier-releases).

## The audit chain across an upgrade

The audit log is a hash chain. At the first start of a release that adds the chain, the gateway chains the earlier records once, in their original order. A replica of an earlier release that writes to the same database writes records without a chain position, and it prunes records without an anchor. Both actions show as a broken chain.

Thus stop each replica of the earlier release before the first replica of the new release starts. Do not run the two releases on one database at the same time. After the upgrade, verify the chain:

```bash
rm -f audit-verify.json
starport audit verify &&
  curl --fail-with-body -sS -o audit-verify.json -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
  "$STARPORT_URL/api/v1/admin/audit/verify" \
  && jq '{ok, checked, broken_seq, reason}' audit-verify.json \
  && jq -e '.ok == true' audit-verify.json
```

The command prints `Audit chain verified: <n> records, seq <first> to <last>, after <time>.` and exits with status `0`. The route returns `"ok": true`, and the last line is `true`. The route returns `200` for a broken chain too, so read the `ok` value, not the status code. A broken chain makes the command print `Audit chain broken at seq <n>: <reason>.` and exit with status `1`. The route then returns `"ok": false` with `broken_seq` and `reason`. For the audit log, refer to [Diagnostics and observability](observability.md#audit-log).

## Upgrade a single gateway

**Audience:** An operator who upgrades one gateway that uses local storage.

**Before you start:**

- Get the release notes for the new version.
- Get an admin gateway API key in `$STARPORT_ADMIN_KEY`.
- Get a location for an offline backup that only operators can read.

**Steps:**

1. Record the current version: `OLD_VERSION=$(starport version --json | jq -er '.version')`.
2. Stop the gateway.
3. Take an offline backup of the configuration, data, and state directories.
4. Install the new binary.
5. Inspect earlier default locations with the new binary, and run the startup checks.
6. Start the gateway.

```bash
rm -f legacy.json
starport config paths --legacy --json > legacy.json &&
  jq -e '(. // []) | length == 0' legacy.json &&
  starport config validate &&
  starport doctor --probe --json | jq -e '.ok'
```

For a Homebrew installation, install the new binary with these commands.

```bash
brew update
brew upgrade --cask agentstation/tap/starport
```

**Expected result:** The step 5 block prints `true` two times: `config paths --legacy` lists no abandoned path, and the doctor output shows `"ok": true`. If `--legacy` lists a path, the block prints `false` and stops. The gateway starts and serves requests.

**Verification:**

```bash
rm -f ready.json status.json
NEW_VERSION=$(starport version --json | jq -er '.version') &&
  curl -fsS -o ready.json "$STARPORT_URL/health/ready" &&
  jq -e --arg new "$NEW_VERSION" --arg old "$OLD_VERSION" '.status == "ok" and .version == $new and $new != $old' ready.json &&
  curl --fail-with-body -sS -o status.json -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
    "$STARPORT_URL/api/v1/admin/catalog/status" &&
  jq -er '.route_validation.accepted.generation_id | select(length > 0)' status.json &&
  starport audit verify
```

The first `true` shows that the gateway is ready and runs the new version, which is not the version of step 1. The block then prints the ID of the accepted generation and `Audit chain verified`. A failed check stops the block before the audit line.

**If it fails:** If `--legacy` lists a path, set explicit paths to keep the earlier locations. A change of selector does not copy files. Stop the gateway and install the earlier binary. Restore the offline backup if the new binary changed state. Read [Recover without a console session](../troubleshoot/recovery.md).

**Related settings:**

- `STARPORT_SERVER_SHUTDOWN_TIMEOUT` sets the drain time.
- Refer to [Back up and restore](../storage/backup-and-restore.md).
