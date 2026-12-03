---
title: Authentication and the local admin token
area: operate-starport
order: 1
summary: Select the authentication mode, understand the exposure tripwire, and use and rotate the local admin token to open the console.
---

Starport requires a gateway API key on each inference and management route by default. This topic explains the authentication mode, the exposure tripwire, how Starport keeps gateway API keys and the local admin token, rotation, and how to open the console.

## Authentication modes

The mode is `required` or `disabled`. Four sources can state it. The first source that states the mode wins.

| Source | How | Survives a restart |
| --- | --- | --- |
| Flag | `--no-auth` on `starport serve` or `starport dev` | No |
| Configuration | `STARPORT_SECURITY_AUTH_MODE=disabled` | Yes |
| Console | The switch in Settings | Yes |
| Default | No statement | The mode is `required` |

A flag or a configuration value fixes the mode for the process. The console switch then refuses a change and names the value to change. `GET /api/v1/auth/mode` needs no credential. It reports the mode, its source, and whether this caller can change it.

## The exposure tripwire

Starport does not start with authentication disabled on an address that the network can reach. A loopback address is exempt. To run without keys on a reachable address, add `--allow-remote-no-auth` to `--no-auth`.

Starport checks a stored `disabled` mode against the bind address of each process. If the address is reachable, the gateway uses `required` and logs a warning. The console switch works only from the machine that runs the gateway.

## Gateway API keys and the local admin token

A gateway API key starts with `STARPORT_`. Starport keeps only the SHA-256 hash of the key in the key record in configured key-value storage. It cannot show the key again, so it shows a new key one time only. To issue and scope keys, refer to [Keys and roles](../start/keys-and-roles.md).

The machine makes a local admin token at the first start. The token proves that you are on the machine. It is not a gateway API key. `starport dev --ephemeral` never writes the token file.

A gateway on an address that the network can reach does not start with the first-boot token. That token went to a terminal, so it is safe only on loopback. The gateway stops with this message:

```text
the first-boot token was printed to this machine's terminal, so it is safe only where it was born. Run "starport auth rotate" and start again
```

Run `starport auth rotate`, and then start the gateway again.

| | Gateway API key | Local admin token |
| --- | --- | --- |
| Belongs to | An account | No account |
| Proves | The identity of the caller | Access to the machine |
| Stored as | A SHA-256 hash in the key record | One file with mode `0600` |
| Prefix | `STARPORT_` | `starport_local_` |
| Revoked by | Deletion of the key | `starport auth rotate`, then a gateway restart |

| Command | Effect |
| --- | --- |
| `starport auth status` | Shows the generation, the age, and the exposure of the token |
| `starport auth token` | Prints the token. `--copy` puts it on the clipboard. |
| `starport auth url` | Prints a one-time launch link. `--open` opens it. |
| `starport ui` | Makes a launch link and opens the console |

`starport ui` reads the token file and does not call the gateway. It makes a link while the gateway is down.

## Opening the console

A console session is a signed HttpOnly cookie. Three grants can start a session.

| Grant | Presents |
| --- | --- |
| `ticket` | A one-time launch ticket in the URL |
| `local-token` | The local admin token, pasted on the first-contact page |
| `identity` | An identity provider sign-in. Refer to [Identity providers and account selection](identity.md). |

An operator who is not at the machine can use a gateway API key in the console. That key authenticates a caller, and Starport meters its use against an account. For the console pages, refer to [Use the console](console.md).

## Rotate the local admin token

A running gateway keeps the token that it read at startup. A rotation writes a new token file, but it does not change the running process. The earlier token, its launch links, and its console sessions continue to work until the gateway restarts. After the restart, none of them work.

**Audience:** An operator who binds a gateway to a reachable address, or who thinks that the token leaked.

**Before you start:**

- Get shell access to the gateway host as the account that runs the gateway.
- Make sure that you can stop and start the gateway process, for example with its service manager.

**Steps:**

1. Record the generation of the current token:

   ```bash
   BEFORE=$(starport auth status --json | jq -er '.generation // 0') && echo "generation: $BEFORE"
   ```

   The block prints `generation: 0` when the machine has no token. A rotation also works in that case.

2. Run `starport auth rotate`.
3. Stop the gateway and start it again.
4. Run `starport ui` to open a new console session.

**Expected result:** The generation increases. After the restart, each earlier launch link and each earlier console session stops working. The new launch link opens the console.

**Verification:**

```bash
starport auth status --json |
  jq -e --argjson before "$BEFORE" '.generation > $before and .rotated_at != null' ||
  echo "FAIL: the token generation did not increase"
```

The command prints `true`: the generation is higher than in step 1, and the token has a `rotated_at` time. Then open an earlier launch link. The console refuses it.

The text output of `starport auth rotate` ends with this line. With `--no-secret --json`, the output has `"restart_required": true`.

```text
A running gateway keeps the token it read at startup. Restart it for this one to take effect.
```

**If it fails:** Starport refuses an unreadable token file on each read path and does not replace it. `starport auth rotate` repairs the file. If an earlier console session still works, the gateway did not restart. For other failures, read [Recover without a console session](../troubleshoot/recovery.md).

**Related settings:**

- `STARPORT_SECURITY_AUTH_MODE` sets the authentication mode.
- `starport auth rotate --no-secret` reports the rotation and does not print the secret.
- Refer to [Keys and roles](../start/keys-and-roles.md).
