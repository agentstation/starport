# Configuration package

The configuration package owns source precedence, platform paths, decoding,
and validation. Loading reads process state but does not change it.

## Source precedence

Starport resolves each value in this order:

1. A `STARPORT_` process environment variable.
2. The first environment file that defines the value.
3. A built-in default.

`STARPORT_CONFIG_MANAGEMENT` selects the authority for deployment-scope
catalog settings. `local` and `external` use the order above. `shared` replaces
every deployment-scope catalog value with the stored shared revision. The
application applies that revision at startup through `ApplySharedRevision`.
Starmap `ResolveAuthority` decides the winner. Local deployment values then
appear in `EffectiveReport` as ignored, with their origin and the
`shared-authority` reason.

Bootstrap values and node-scope values always use the order above. A shared revision never supplies them. Requests read the
loaded `Config` only.

Permission clock settings also accept the canonical `STARMAP_CATALOG_PERMISSION_CLOCK_` names.
The loader resolves each alias within its source, after the corresponding `STARPORT_` name.
Thus, a process environment alias precedes a file value. An explicit empty value never selects an alias.
Starmap owns the clock schema, parsing, and bound validation. Loading starts no native observation.

The standard loader reads one platform file named `config.env`. It uses these
locations:

| Platform | File |
|---|---|
| Linux and other Unix systems | `$XDG_CONFIG_HOME/starport/config.env`, or `$HOME/.config/starport/config.env` when `XDG_CONFIG_HOME` is empty |
| macOS | `$HOME/Library/Application Support/starport/config/config.env` |
| Windows | `%AppData%\starport\config.env` |

The Starmap `productpaths` package supplies the platform roots. The
[path reference](../../docs/site/configure/paths.md) gives the configuration,
data, state, and cache roots of each platform. Tests can inject a different
root and environment map without changing global process state.

## Managed paths

Each managed path has its own root:

| Concept | Default path |
|---|---|
| Environment file | `<config>/config.env` |
| Badger data | `<data>/badger` |
| SQLite database | `<data>/sqlite/starport.db` |
| Catalog runtime state | `<state>/catalog/runtime/<instance>` |

`STARPORT_HOME` puts the four roots under one directory. `STARPORT_CONFIG_DIR`,
`STARPORT_DATA_DIR`, `STARPORT_STATE_ROOT`, and `STARPORT_CACHE_DIR` move one
root each.

A configured path value must be absolute. The loader refuses a relative value
unless `STARPORT_RELATIVE_PATH_BASE=config` is set. With that value, Starport
resolves a relative path from the configuration root. This rule makes file
behavior independent of the directory that starts the process.

## Secure local defaults

By default, the HTTP server listens on `127.0.0.1:7827`. When that port is
busy, `starport dev` tries other ports, and `starport serve` exits. Refer to
[Local Development](../../docs/OPERATOR-GUIDE.md#local-development). CORS is
off until an operator enables it. A supplied credential master key must
contain at least 32 bytes.

On an empty local root, the first run of `starport dev` or `starport serve`
creates the standard local file with mode `0600`. Initialization creates the
credential master key and the first named identity. It does not replace an
existing file or identity store.

The container image explicitly listens on `0.0.0.0` because publishing a
container port is an operator action. It sets `STARPORT_CONFIG_DIR` to
`/var/lib/starport/config/starport`, which is its writable configuration root.
It stores Badger data under `/var/lib/starport/data/badger`.

## Environment variables

All external fields use the `STARPORT_` prefix. For example:

```bash
STARPORT_SERVER_PORT=7827
STARPORT_STORAGE_MODE=badger
STARPORT_LOGGING_LEVEL=info
```

[The settings reference](../../docs/site/generated/settings.md) lists the
catalog settings from the Starmap schema and the tagged `Config` fields. It
does not list the inputs that the loader reads separately: the path and
identity roots, the `STARPORT_CATALOG_PERMISSION_CLOCK_` settings, the
unprefixed `OTEL_EXPORTER_OTLP_` endpoints, and the provider credential names.
[Configuration precedence](../../docs/site/configure/precedence.md#bootstrap-variables)
lists the bootstrap variables. The
[operator guide](../../docs/OPERATOR-GUIDE.md#internal-authority-qualification)
lists the permission clock settings.
[Provider credentials](../../docs/site/configure/provider-credentials.md#set-an-environment-credential)
describes the credential names. [`.env.example`](../../.env.example) is a short example. Starmap
acquisition credentials stay separate from Starport inference credentials.

## Budget admission

`STARPORT_BUDGET_ADMISSION_MODE=atomic` is the default and the only supported mode.
Each provider attempt reserves required budget capacity through the configured storage authority.
Standalone deployments use Badger. Shared deployments use independently approved Valkey with PostgreSQL recovery records.
Confirmed absent budgets need no reservation.

Other mode values fail configuration validation before startup.
Local quota leases and cached balances cannot authorize spending.
Memory caches for authorization and catalog routing remain independent of budget reservations.

## Provider credential references

The active Starmap catalog defines each provider field. Without an explicit
reference, Starport checks the derived `STARPORT_<PROVIDER>_<FIELD>` value
first. It then checks each conventional environment name of the field, in
catalog order.

Set `STARPORT_<PROVIDER>_<FIELD>_REFERENCE` to select an explicit `env:`,
`file:`, Google Cloud Secret Manager, Azure Key Vault, AWS Secrets Manager,
Vault KV v2, or OpenBao KV v2 source. The reference precedes ambient values.
Set the matching `_REFERENCE_FALLBACK_AMBIENT` value to `true` only when a
typed `not_configured` result can use ambient discovery. Other source failures
stay terminal.

The credential resolver owns initial resolution, caching, single-flight work,
refresh, revocation, and expiry. Secret-store network access does not occur on
a warmed cache hit. Direct-source material has a five-minute refresh interval
by default. Set `STARPORT_CREDENTIAL_SOURCES_REMOTE_REFRESH_INTERVAL` to a
different positive duration.

## Inspection

Use these commands to inspect the resolved configuration:

```bash
starport config paths
starport config show
starport config validate
```

`config show` uses the configuration schema to replace each secret and URL
with `<redacted>`. Loader errors report only the failed loading stage. These
commands never show configured values in an error and never change process or
file state. With `--json`, validation writes `valid: false` and a safe loading
stage before it returns a nonzero status.

`starport doctor` uses the same loader. Passive diagnosis does not open
storage. It does not send provider inference.

A selected cloud identity can use its authentication network during credential
resolution. A selected direct secret reference can do the same.
`starport doctor --probe` opens configured storage through a write-blocking
adapter and checks the stored catalog and identity state. If Badger needs
writable recovery, the probe skips storage inspection and gives recovery
instructions. It also skips this inspection on platforms where Badger does not
support read-only mode.

## Request limits

The configuration holds only the global default request window:

| Variable | Default |
|---|---|
| `STARPORT_SECURITY_ENABLE_RATE_LIMITING` | `true` |
| `STARPORT_RATE_LIMITING_DEFAULT_REQUESTS_PER_MINUTE` | `60` |
| `STARPORT_RATE_LIMITING_WINDOW_SIZE` | `1m` |

There is no rules file. Request limits for a gateway API key or an account are
part of the identity record. A key that has its own request limit uses it
instead of the default. An account limit applies to all keys of the account.
Refer to
[Rate limits](../../docs/site/api-compatibility/errors-and-limits.md#rate-limits).
