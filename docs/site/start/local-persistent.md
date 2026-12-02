---
title: Run a persistent local gateway
area: start
order: 2
summary: Install Starport, start the development gateway, which initializes persistent state on the first run, and restart it with the same key.
---

`starport dev` runs a persistent local gateway. The gateway keeps its keys, records, and uploaded files on one machine, under the platform storage root. It runs as one process with Badger, SQLite, and local file storage. `starport serve` runs the same gateway from the same root on a fixed port.

## Install Starport

Starport supports macOS on Apple silicon, Linux on x86-64 and ARM64, and Windows on x86-64 and ARM64. Install the released Homebrew cask on macOS or Linux:

```bash
brew trust --cask agentstation/tap/starport
brew install --cask agentstation/tap/starport
starport --version
```

To upgrade an installed cask, run `brew update` and then `brew upgrade --cask agentstation/tap/starport`.

Each release of the `agentstation/starport` repository on GitHub has checksummed archives for macOS, Linux, and Windows. The macOS release binary is not notarized. After you extract a macOS archive, remove the quarantine attribute, if present, before the first run. The Homebrew cask does this step for you.

```bash
if xattr -p com.apple.quarantine ./starport >/dev/null 2>&1; then
  xattr -d com.apple.quarantine ./starport
fi
```

The other commands call `starport`. After you extract an archive, copy the binary to a directory on your `PATH`, for example `sudo install -m 0755 ./starport /usr/local/bin/starport`. You can also type `./starport` in place of `starport`.

To build from source, install Go 1.27.4, Node.js 24, and pnpm 11.22.0. Then run these commands:

```bash
git clone https://github.com/agentstation/starport.git
cd starport
make build
./starport --version
```

`make build` writes the binary to `./starport` in the repository. Copy it to a directory on your `PATH` as for an archive, or type `./starport` in place of `starport`.

The commands on this page use Bash. For Windows, refer to [Run the gateway from Windows PowerShell](#run-the-gateway-from-windows-powershell).

## Initialize and start the gateway

**Audience:** a developer or an operator who runs one gateway process on one machine.

**Before you start:**

- Install Starport.
- Get a provider credential. The examples on this page use `openai/gpt-4o-mini`, so they need `OPENAI_API_KEY`. For another provider, set its credential and use one of its models in the requests.

**Steps:**

1. Set the provider credential, and start the gateway in the same terminal:

   ```bash
   export OPENAI_API_KEY="replace-with-provider-credential"
   starport dev
   ```

   On an empty local root, the first run creates the configuration, the master key, and the first identity, `local-admin`. Then it starts the gateway and opens the console in a browser.

2. Save the gateway API key and the `URL:` value that the first run prints. The command shows the key one time only.
3. Keep the terminal open while you use the gateway.

**Expected result:** On a default macOS installation, the first run prints this output on standard output. The gateway writes its JSON log lines to standard error.

```text
Initialized Starport.
Configuration: /Users/<user>/Library/Application Support/starport/config/config.env
Data: /Users/<user>/Library/Application Support/starport/data
Gateway API key (shown once): <generated-gateway-api-key>
Starport development gateway
URL: http://127.0.0.1:7827
Authentication: required
Console (one-time launch link): http://127.0.0.1:7827/launch?lt=<ticket>
```

The gateway listens on `http://127.0.0.1:7827`. When another process holds port 7827, `dev` binds a fallback port. Then the line `Port 7827 is busy. Bound port 7373.` comes before the URL line. Use the printed URL in the commands on this page. A port from `STARPORT_SERVER_PORT` or the configuration file turns off the fallback.

The console opens in a browser with a session that this machine issued. The launch link is not a key. Add `--no-open` to print the link and keep the browser closed. `starport ui` opens a new link at any time.

To check the gateway, set the printed URL in a second terminal and send the health requests:

```bash
export STARPORT_URL="<printed-url>"
curl --fail "$STARPORT_URL/health/live"
curl --fail "$STARPORT_URL/health/ready"
```

Both commands exit with status 0. `/health/live` answers when the process responds. `/health/ready` answers when the gateway can accept requests. Neither route needs a credential.

**If it fails:**

- If `dev` or `serve` reports that the setup state is incomplete, an earlier first run stopped before it completed. Inspect the named configuration file, then run `starport auth bootstrap --recover`. The command retries the interrupted setup.
- If `dev` names a setting that it refuses, the configuration moves management or storage away from the platform roots. Remove the setting, or run `starport serve` for that configuration.
- If `/health/ready` returns `503 not_ready`, the gateway has no authorization or catalog prerequisite yet. Read the startup log, then run `starport doctor`.
- If the console does not open, run `starport ui --no-open` and open the printed link.

**Related settings:** `STARPORT_HOME`, `STARPORT_SECURITY_MASTER_KEY`, `STARPORT_SERVER_PORT`.

## Check the model list and a callable offering

**Audience:** a client developer who has a gateway API key with the scopes `models:read` and `chat:write`. The first key of a local gateway has the `*` scope, which includes both.

**Before you start:**

- Start the gateway. Keep its terminal open.
- In a second terminal, set the printed URL and the gateway API key:

  ```bash
  export STARPORT_URL="<printed-url>"
  export STARPORT_API_KEY="<printed-gateway-api-key>"
  ```

**Steps:**

1. Request the model list:

   ```bash
   curl --fail-with-body \
     -H "Authorization: Bearer $STARPORT_API_KEY" \
     "$STARPORT_URL/api/v1/models"
   ```

   The list holds the models that have a route for this key. It does not check provider credentials, so a model with no provider credential stays in the list. Catalog policy, the runtime availability state, and the key and account permissions select the models. Refer to [Model discovery and readiness](../catalog-lifecycle/discovery.md#discovery-compared-with-the-model-lists) for the full rule.

2. Send one small request with a model ID from the list. The prompt holds the current time. This reduces the chance that the gateway response cache answers it:

   ```bash
   curl --fail-with-body --include \
     -H "Authorization: Bearer $STARPORT_API_KEY" \
     -H "Content-Type: application/json" \
     -d "{\"model\":\"openai/gpt-4o-mini\",\"max_tokens\":16,\"messages\":[{\"role\":\"user\",\"content\":\"Name one prime number. Run $(date +%s).\"}]}" \
     "$STARPORT_URL/api/v1/chat/completions"
   ```

**Expected result:** The model list is a JSON object with a `data` array that contains the model ID. The chat request returns `200` with a chat completion.

A `200` response proves that the provider accepted the credential for this offering, unless the response has the header `X-Cache: HIT`. A cache hit comes from the gateway response cache and sends no provider request. Change the prompt and send the request again.

**If it fails:**

- `401` with `Missing API key` or `Invalid API key`: the request has no valid gateway API key. Check `STARPORT_API_KEY`.
- `401` with `Provider credentials are not configured.`: the gateway has no provider credential for the model. Stop the gateway, export the provider credential, for example `OPENAI_API_KEY`, in the gateway terminal, and start the gateway again.
- `403`: the gateway API key does not hold the scope for the route.
- A listed model fails at the provider: Starport records authentication, quota, and billing failures in its provider state. Refer to [Catalog failures](../troubleshoot/catalog-failures.md).

**Related settings:** `STARPORT_CACHE_MODELS_ENABLED`, `OPENAI_API_KEY`.

## Restart the gateway

Press Ctrl+C to stop the gateway. Then start it again:

```bash
starport dev
```

The next run reads the same configuration file, master key, and stores. It prints no gateway API key. The key from the first run still works.

`starport serve` uses the same root, configuration, and keys. It binds only its configured port, and it opens no browser. The default port is 7827. When another process holds that port, serve stops with an error. If `dev` printed a fallback port, set `STARPORT_SERVER_PORT` to a free port before you start `serve`, and set `STARPORT_URL` to the new address. Use it for a gateway that clients reach at one fixed port. Press Ctrl+C to stop `dev`. Then start `serve`:

```bash
starport serve
```

To open the console of a running `serve` process, run this command in a second terminal:

```bash
starport ui
```

## Run the gateway from Windows PowerShell

**Audience:** a developer who uses PowerShell on Windows on x86-64 or ARM64.

**Steps:**

1. Download `starport_<version>_windows_x86_64.zip`, or `starport_<version>_windows_arm64.zip` for ARM64, from GitHub Releases. Extract it, and add the folder to the `PATH` of the terminal:

   ```powershell
   Expand-Archive -Path ".\starport_<version>_windows_x86_64.zip" -DestinationPath "$env:LOCALAPPDATA\Programs\starport"
   $env:Path = "$env:LOCALAPPDATA\Programs\starport;$env:Path"
   starport --version
   ```

2. Set the provider credential, and start the gateway in the same terminal. Save the gateway API key and the `URL:` value that it prints:

   ```powershell
   $env:OPENAI_API_KEY = "replace-with-provider-credential"
   starport dev
   ```

3. In a second terminal, check readiness and send one chat request:

   ```powershell
   $env:STARPORT_URL = "<printed-url>"
   $env:STARPORT_API_KEY = "<printed-gateway-api-key>"
   Invoke-RestMethod "$env:STARPORT_URL/health/ready"
   $body = @{
     model = "openai/gpt-4o-mini"
     max_tokens = 16
     messages = @(@{ role = "user"; content = "Name one prime number. Run $(Get-Random)." })
   } | ConvertTo-Json -Depth 4
   $response = Invoke-WebRequest -UseBasicParsing -Method Post `
     -Uri "$env:STARPORT_URL/api/v1/chat/completions" `
     -Headers @{ Authorization = "Bearer $env:STARPORT_API_KEY" } `
     -ContentType "application/json" -Body $body
   $response.StatusCode
   $response.Headers["X-Cache"]
   $response.Content
   ```

**Expected result:** The readiness check shows `ok`. The chat request shows `200` and a chat completion. A `200` with `X-Cache` `HIT` came from the gateway response cache. Send the request again with a new prompt. A failed request stops with an error that shows the status. Use [Check the model list and a callable offering](#check-the-model-list-and-a-callable-offering) to read the message.

## What initialization writes

The first run of `starport dev` or `starport serve` writes the platform `config.env` file with mode `0600`. The file holds a generated master key. Starport uses the master key to encrypt stored provider credentials. A master key that you supply must contain at least 32 bytes.

The first run also creates the first gateway identity in the Badger directory. Starport keeps a SHA-256 lookup hash of each gateway API key, not the key. Refer to [Authentication and the local admin token](../operate-starport/authentication.md) for the key and token details.

Initialization does not select a provider. It does not copy or store provider inference credentials. Those credentials stay in the process environment or in their secret references.

Run `starport config paths` to see each location. Refer to [Files and paths](../configure/paths.md) for the defaults on each platform.

## Keep the master key

Back up the master key with the data directory. Without the key, Starport cannot decrypt the stored provider credentials. Refer to [Back up and restore](../storage/backup-and-restore.md) before you copy a data directory.

## Production form of initialization

Configured storage does not initialize itself. A production deployment keeps its configuration in the environment or in a secret manager. Set the storage, master key, and provider values first. Then create the first identity:

```bash
starport auth bootstrap --name primary-admin
```

This command writes no local configuration file. It opens the configured Badger or Valkey store and refuses a store that already contains an identity. It also refuses a clean local root, because the first run of `starport dev` or `starport serve` initializes that root. It prints the new gateway API key one time. Save the key in a secret manager before you start the gateway.

Always check the exit status of the command:

- If the command cannot print the key, it releases the first identity and its setup claim. You can run the command again.
- If a remote write has an uncertain result, the command prints the key before it reports the storage error. Keep that key while you examine the store.

## Next steps

- Issue more keys. Refer to [Keys and roles](keys-and-roles.md).
- Run a gateway that keeps nothing. Refer to [Run a scratch development gateway](temporary-development.md).
- Compare this gateway with the other targets. Refer to [Architecture targets](../architecture/targets.md).
