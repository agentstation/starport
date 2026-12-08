# Starport v1 Operator Guide

Last updated: 2026-12-02

This guide covers a single Starport process and a Valkey-backed multi-node
deployment. It holds reference details that the
[documentation site](site/index.md) does not hold, and it links to the site for
each procedure. Starport starts when storage, Starmap, and the initial gateway
identity are usable. Provider credential state does not control gateway
readiness.

The security review answers live in the
[security posture document](SECURITY-POSTURE.md).

## Requirements

- Go 1.27.4 for a source build.
- A writable Badger path, or a reachable Valkey service.

Local initialization generates the credential-encryption master key. A
production deployment must supply a master key with at least 32 bytes through
its environment or secret manager. Do not use that value as a gateway API
key. Starport stores only the SHA-256 hash of each gateway API key.

## Local Development

`starport dev` starts a persistent development gateway. Follow
[Run a persistent local gateway](site/start/local-persistent.md#initialize-and-start-the-gateway)
for the procedure, the output, and the health checks.

The command binds to `127.0.0.1`. It reads `config.env` and the process
environment through the same loader as `starport serve`. It forces loopback
and plain HTTP, and it writes its logs to standard error. On an empty local
root, the first run initializes the root and prints the new gateway API key
one time. Refer to [Initialize Persistent State](#initialize-persistent-state).
A later run reads the same root, and the key from the first run continues to
work. `starport dev` and `starport serve` share one root and one key set.

The gateway uses port 7827. When another process holds port 7827, `dev` tries
these ports in this order:

1. Port 7373.
2. Port 7678.
3. Twenty random ports from 7000 through 7999.
4. Any free port.

It prints `Port 7827 is busy. Bound port 7373.` before the `URL:` line. A port
from `STARPORT_SERVER_PORT` or the configuration file turns off the fallback.
`starport ui` and `starport auth url` read the bound port from
`gateway-endpoint.json` in the state directory.

`--no-open` prints the console link and does not open a browser. `--no-auth`
serves without a gateway API key. The banner then reports
`Authentication: disabled` and prints no key.

Persistent development refuses a configuration that it cannot own. It refuses
shared or external management. It also refuses KV, SQL, file, and cache
settings that move storage away from the platform roots. The error names each
setting and offers `starport serve` or `starport dev --ephemeral`.

The commands in this guide use these variables. Set them in a second terminal
from the values that the gateway printed:

```bash
export STARPORT_URL="<printed-url>"
export STARPORT_API_KEY="<gateway-api-key>"
export STARPORT_ADMIN_KEY="<admin-gateway-api-key>"
```

`STARPORT_ADMIN_KEY` holds a gateway API key with the `admin` scope or the `*`
scope. The key from the first run has the `*` scope. Refer to
[Use an admin gateway API key](site/start/keys-and-roles.md#use-an-admin-gateway-api-key).

The model list shows the active Starmap catalog view. It does not prove that a
provider accepts its resolved credential. The first inference attempt gives
that evidence.

`starport dev --ephemeral` starts a scratch gateway that keeps no data. Refer
to [Run a scratch development gateway](site/start/temporary-development.md).

## Deployment recovery

Use [Coordinated deployment recovery](RECOVERY.md) for stopped deployment
backups, activation, and exact retries. Keep all writers fenced until the
gateway reports ready again.

## Development scratch recovery

A scratch gateway keeps its catalog state and uploaded files in a private
`starport-dev-` directory under the temporary directory of the operating
system. A later development run removes an abandoned directory only when it
has a valid ownership record and gets the exclusive lock. It never selects a
directory from its name or process identifier alone. Refer to
[Scratch directory recovery](site/start/temporary-development.md#scratch-directory-recovery)
for the directory layout, the scan limits, and the manual procedure.

## Authentication Mode

Starport requires a gateway API key on each inference and management route by
default. Four sources can state the mode, and the first source that states it
wins: the `--no-auth` flag, `STARPORT_SECURITY_AUTH_MODE=disabled`, the console
switch under Settings, and the default `required`. A flag or a configuration
value fixes the mode for the process, and the console switch then refuses and
names the value to change.

```bash
curl --fail-with-body "$STARPORT_URL/api/v1/auth/mode"
```

That route needs no credential in either mode. It reports the mode, the source
that stated it, and whether this caller can change it.

[Authentication](site/operate-starport/authentication.md) gives the procedures
and the reference for these topics:

- [Authentication modes](site/operate-starport/authentication.md#authentication-modes).
- [The exposure tripwire](site/operate-starport/authentication.md#the-exposure-tripwire):
  `--allow-remote-no-auth`, and a stored `disabled` mode on a reachable address.
- [Gateway API keys and the local admin token](site/operate-starport/authentication.md#gateway-api-keys-and-the-local-admin-token).
- [Opening the console](site/operate-starport/authentication.md#opening-the-console):
  the `ticket`, `local-token`, and `identity` grants.
- [Rotate the local admin token](site/operate-starport/authentication.md#rotate-the-local-admin-token).

The `identity` grant ships inert. With no identity provider configured, it
refuses each request with `ErrIdentityProviderNotConfigured`, and the identity
routes answer that this deployment has no identity provider. Only that grant
uses the vocabulary of identity. `scripts/verify-console-session-grants.sh`
enforces that rule.

An unreadable token file is refused on each read path. Starport does not
replace it, because a new token would discard a secret that the operator can
still hold. `starport auth rotate` is the only command that repairs the file.
A running gateway reads the token only at startup, so restart the gateway after
a rotation.

### Identity providers

An enterprise deployment can authenticate people through an identity provider.
Three paths exist: an OAuth application for each provider, enterprise SSO
through WorkOS, and a generic [OpenID Connect](#openid-connect) issuer.
[Identity](site/operate-starport/identity.md) gives the
[paths](site/operate-starport/identity.md#identity-paths), the
[redirect address](site/operate-starport/identity.md#redirect-address), and the
[configuration procedure](site/operate-starport/identity.md#configure-an-identity-provider).

The identity records live in the relational store. Startup refuses a path with
part of its configuration, for example an ID without its secret, a WorkOS key
without its client, or WorkOS with no organization or connection. The identity
routes stay mounted on each deployment. `GET /console/identity/providers`
returns the configured list, which can be empty, and the other identity routes
answer `503` and name the settings.

### OpenID Connect

Starport uses the authorization code flow with PKCE, a state value, and a
nonce. It verifies the signature of each ID token against the issuer keys
(JWKS), and it verifies the issuer, the audience, the expiry, and the nonce.
The redirect URI is `<base>/console/identity/oidc/callback`.

These facts are not on the site:

- Starport records the subject as `oidc:<sub>`.
- Starport records the `email` claim only when the `email_verified` claim is
  the boolean `true`. Otherwise the user has no email.
- The groups claim can be an array of strings or one string.
- An Entra ID style issuer puts group object IDs, not names, in the groups
  claim. Use the IDs in the role settings.
- Starport discovers the issuer at startup in the background, with a limit of
  10 seconds. If discovery fails, the gateway starts without the provider, and
  a request to the provider fails until discovery succeeds. Starport tries
  discovery again on a request, at most one time in 30 seconds.
- Starport reads `STARPORT_IDENTITY_OIDC_CLIENT_SECRET_REFERENCE` one time,
  when the provider first becomes ready, and keeps the value in memory. After
  you rotate the secret, restart the gateway.

### Identity roles

Each identity user has one role: `member` (the default), `auditor`, or
`admin`. The `auditor` role adds `admin:read`, and it cannot read the shared
provider credentials. [Identity roles](site/operate-starport/identity.md#identity-roles)
gives the scopes of each role and the mapping settings
`STARPORT_IDENTITY_ROLES_ADMIN_GROUPS`, `STARPORT_IDENTITY_ROLES_ADMIN_EMAILS`,
`STARPORT_IDENTITY_ROLES_AUDITOR_GROUPS`, and
`STARPORT_IDENTITY_ROLES_AUDITOR_EMAILS`.

Starport applies the mapping each time the user authenticates. A role that the
mapping set belongs to the mapping, and the console cannot change it. An admin
can set the role of an unmapped user on the Members page, or with
`PUT /api/v1/admin/users/{user_id}/role` and the body `{"role": "auditor"}`.
An open session gets the new role on its next request. The audit log records
`user_role.update` for an admin change and `user_role.map` for a mapping
change. `GET /api/v1/auth/access` returns the admin access of the caller as
`none`, `read`, or `write`. A user record from before roles existed reads as
`member`, so an upgrade needs no migration.

### Identity account selection

An identity session can use only the accounts that the grants of its user or
teams name. [Identity account selection](site/operate-starport/identity.md#identity-account-selection)
gives the rule. The console account picker is not complete, so an API client
must send `X-Starport-Account-ID` when the grants name more than one account.
Starport returns `409 account_selection_required` when that header is absent,
and `403` for an account that no grant names. No grant gives access to the
default account of the deployment without a grant that names it.

For a cross-origin client, set `STARPORT_SECURITY_ENABLE_CORS=true` and name
the console origin in `STARPORT_SECURITY_ALLOWED_ORIGINS`. With CORS active,
the server permits the account selection header. A session credential needs an
explicit origin. The wildcard origin does not permit session credentials.

The removal of a user, a grant, or a team membership makes the affected
authorization invalid.

### Directory provisioning (SCIM)

[Directory provisioning with SCIM](site/operate-starport/identity.md#directory-provisioning-with-scim)
gives the procedure. SCIM needs a configured identity provider. Without one,
each SCIM route returns `503` after the token check. The SCIM base URL is the
identity callback base URL with `/scim/v2` added.

Issue the SCIM token under Settings, Directory provisioning, or with
`POST /api/v1/admin/scim/token`. The response shows the secret one time. A new
issue removes the old tokens at once. `GET /api/v1/admin/scim` shows the base
URL and the issue time, and never a secret. The SCIM token reaches only
`/scim/v2`. No other key or console session reaches `/scim/v2`, and
`STARPORT_SECURITY_AUTH_MODE=disabled` does not open it. The key routes refuse
the `scim` scope.

Okta values, in the SCIM app integration:

| Okta setting | Value |
| --- | --- |
| SCIM connector base URL | The SCIM base URL |
| Unique identifier field for users | `userName` |
| Supported provisioning actions | Push New Users, Push Profile Updates, Push Groups, Import New Users and Profile Updates |
| Authentication Mode | HTTP Header |
| Authorization | The SCIM token |

Starport accepts the token with or without the `Bearer ` prefix. If the
integration wizard offers Header and Bearer, select Bearer.

Microsoft Entra ID values, in the enterprise application. On the Provisioning
tab, select New configuration. An older page asks for Provisioning Mode, and
the value is Automatic. Then, under Admin Credentials:

| Entra setting | Value |
| --- | --- |
| Tenant URL | The SCIM base URL |
| Secret Token | The SCIM token |

Select Test Connection before you save. Keep the default Entra attribute
mappings. `userName` takes the user principal name. Starport reads
`emails[type eq "work"].value` and the `active` switch that Entra sends.

The SCIM surface supports:

- `GET`, `POST`, `PUT`, `PATCH`, and `DELETE` on `/Users` and `/Groups`.
- The filters `userName eq "…"` and `externalId eq "…"` on users, and
  `displayName eq "…"` and `externalId eq "…"` on groups. Another filter
  returns `400` with `scimType` `invalidFilter`.
- `startIndex` and `count` paging, at most 200 resources on a page.
- `excludedAttributes=members` on groups.
- A weak `ETag` on each resource. A stale `If-Match` returns `412`.
- `/ServiceProviderConfig`, `/ResourceTypes`, and `/Schemas`.

Each response is `application/scim+json`, and each error uses the SCIM error
schema.

A user `userName` is unique without case. The store enforces this rule, so two
concurrent creates of one `userName` give one `201` and one `409` with
`scimType` `uniqueness`. A rename to a `userName` that another user holds also
returns `409`. An `externalId` compares exactly and is not unique.

`STARPORT_IDENTITY_SCIM_REQUESTS_PER_MINUTE` sets the requests that one SCIM
token can send in a minute. The default is 600. A value of 0 also selects 600,
and startup refuses a negative value. The limit applies when
`STARPORT_SECURITY_ENABLE_RATE_LIMITING` is off. A request limit on the token
itself replaces this value. A request above the limit returns `429` with a
`Retry-After` header and the `X-RateLimit-*` headers.

A provisioned user has no session until the person authenticates through the
identity provider. The first arrival with a verified email equal to the SCIM
`userName` or primary email links that person to the user, and the link is
permanent. A later arrival with the same email and a different provider subject
is refused. When SCIM creates a user whose email an existing identity user
verified, Starport adopts that user. Starport does not adopt a user whose email
is not verified.

A SCIM group is a team. The directory owns its name and its members, so the
console cannot change them. The console can set the team budget and its account
grants. The role mapping matches the group `displayName` exactly, with case. A
group change maps the role of each member at once.

Deprovisioning has an effect on the next request:

- `active: false` stops each session of the user at once. The user keeps its
  grants and teams, but no session can use them. `active: true` gives them
  back.
- `DELETE` removes the user with each team membership and account grant. Usage
  records and the audit log stay. If the person authenticates again, Starport
  makes a new user with no grants.

The audit log records each SCIM change with the actor `key:<id>` of the SCIM
token. The actions are `scim_user.create`, `scim_user.update`,
`scim_user.delete`, `scim_group.create`, `scim_group.update`,
`scim_group.delete`, and `user_role.map`. Token issue and removal are
`scim_token.issue` and `scim_token.revoke`, with the admin as the actor.

## Batch execution and recovery

[Batches](site/api-compatibility/batches.md) gives the routes and the input
file. This section gives the execution and recovery rules.

Each queued batch line checks the current policy before it runs. Its account
and caller identity stay fixed. Before a line runs, Starport records its input
digest and request identity against the current batch state in one atomic
write. A cancellation through another replica prevents later line claims. A
line that was claimed before the cancellation can finish. A failed or
ambiguous claim acknowledgment permits no dispatch, and a read of a retained
claim does not permit another execution.

Each claimed line gets a stable output file before dispatch. Starport records
the result digest and writes the result bytes before it starts another line in
that worker slot. A process restart keeps the completed line files. If result
storage fails, Starport stops further dispatch, keeps the outstanding batch
claim, and reports `batch_result_storage_unavailable`. It does not repeat the
provider call.

A prepared line file keeps its original expiry. Internal checkpoints do not
appear in ordinary file listings. The storage bound counts checkpoints and
aggregate files while both exist. The worker and the background sweep build
complete aggregates from retained line results, with no provider request. Each
aggregate keeps one stable identity, content digest, and original expiry across
retries. Starport confirms the aggregate bytes and the batch references before
it removes the line checkpoints. A batch status request reads the record and
does not build files.

Peak storage includes line checkpoints and aggregates until cleanup completes.
A quota refusal keeps the retained results. Free legitimate capacity before you
retry recovery. Do not make the original batch bound larger through a
replacement configuration. An incomplete failed run keeps its claims.

After a restart, the background sweep resumes only the lines that durable
records prove never started. It checks the current caller permission before it
claims another line, and each resumed line also needs normal authorization and
budget admission. An uncertain claim never permits an automatic replay.

A batch record keeps a gateway API key hash or a console receipt that is
limited to one account and one batch. It keeps no bearer secret and no
reusable console cookie. An expired receipt, a change of signing key, or a
withdrawn permission prevents new claims. The affected lines stay pending until
recovery can validate permission.

Shutdown refuses new batches and stops later line dispatch. An admitted call
keeps time to finish and store its result. Starport waits for batch cleanup
before it closes its dependencies. If the shutdown deadline expires, `Close`
returns an error and leaves those dependencies open, and a later `Close` call
can finish after the workers drain. A forced process stop needs recovery from
durable evidence. Shutdown alone never gives an untouched line or an uncertain
claim permission to run.

File cleanup confirms permanent retirement before it releases metadata or
quota, so a delayed writer cannot replace a retired identity.

## Initialize Persistent State

For a persistent single-process installation, set the provider credentials and
start the gateway with `starport serve`. `starport dev` without `--ephemeral`
initializes the same root in the same way. `starport serve` initializes the
local root on the first run only when all of these conditions are true:

- The configuration has no master key.
- The setup state is absent: no configuration file and an empty data
  directory.
- The management mode is `local`.
- The listener host is a loopback address.
- The KV, SQL, file, and cache stores use the platform defaults.

[What initialization writes](site/start/local-persistent.md#what-initialization-writes)
gives the files, the `local-admin` identity, and the key output. When a
condition is false, serve does not initialize. Configured storage, shared or
external management, and a network listener need their master key and first
identity before startup. Refer to
[Initialize configured storage](#initialize-configured-storage).
Initialization never replaces existing configuration or identity storage, and
it does not select, copy, or persist provider inference credentials.

If a setup transaction stopped before it completed, serve does not initialize
again. The error names the configuration file to examine and the recovery
command. Examine the file, then run:

```bash
starport auth bootstrap --recover
```

The command completes the interrupted setup and prints the new gateway API key
one time. If the interrupted run stored its key before it stopped, the command
completes the setup and prints no key. Then start the gateway and create a key
in the console under Keys. The command refuses a root that has no interrupted
setup transaction.

The default port changed from 8080 to 7827. Set `STARPORT_SERVER_PORT=8080` to
keep the old port. Docker Compose maps the host port to port 7827 in the
container. Set `STARPORT_PORT=8080` to keep the old host port with Compose.
Change the port of each client base URL, health probe, and scrape target that
names port 8080.

`starport serve` binds only its configured port. When another process holds
that port, serve exits with status 1 before it starts background work. The
error names the port:

```text
HTTP server: port 7827 is busy; stop the process that holds it or set STARPORT_SERVER_PORT to a free port
```

Check process health:

```bash
curl --fail "$STARPORT_URL/health/live"
curl --fail "$STARPORT_URL/health/ready"
```

Liveness reports whether the HTTP process responds. Readiness returns
`503 not_ready` when the common authorization or catalog admission
prerequisites are not available. The probe reads memory only. It does not
contact providers, read caller records, or renew permissions. A ready gateway
does not prove that a given account has credentials, permission, or budget.

Local and replicated deployments use host time and monotonic cache expiry for
gateway authorization. Valkey, PostgreSQL, and MySQL do not need native clock
qualification. A cached permission lasts at most 60 seconds from verification,
and that time includes the policy load. The normal revocation target is two
seconds with a reachable authority. That target is not yet measured for a
fleet.

A known withdrawal restricts the affected new requests at once on the replica
that observes it. A refresh failure cannot extend a receipt. An expired or
invalid receipt needs new evidence. An admitted stream can finish.

Host time controls the absolute expiry of keys and sessions, so keep the host
clock correct. An internal authoritative catalog still needs its qualified
clock and permission receipt. An authorization cache deadline cannot replace
that catalog contract.

Budget windows use the time of the admission authority. A strict budget refuses
unknown capacity.

`STARPORT_BUDGET_ADMISSION_MODE=atomic` is the default and the only supported
budget mode. Each provider attempt reserves capacity before dispatch. An
attempt that fails before its provider call starts releases its reservation,
unless a job owns the attempt. An
uncertain provider charge keeps its reservation. When a stream ends without
provider usage and no job owns the attempt, budget recovery settles the charge
at the full reservation after the last budget window of the attempt ends. When
a gateway stops after dispatch and before settlement, and no job owns the
attempt, budget recovery settles the charge at the full reservation 24 hours
after the last budget window ends. The 24 hours let a request that still runs
on another replica settle with its measured usage first. A settlement at the
full reservation refunds nothing. Configuration validation
refuses local quota leases, cached-balance admission, and disabled admission,
for standalone and shared deployments. These rules do not turn off catalog or
authorization caches. A clock-dependent lease protocol must establish its own
clock bounds.

### Authorization record limits

Each encoded key, account, user, and team record has a 64 KiB limit.
Key and account reads check stored size before copying the value from Badger or returning it from Valkey.
SQL user and team reads suppress oversized payloads before the driver receives them.
An oversized record is an error. It never means that a policy or budget is absent.

Repositories refuse policy writes above the limit. Administrative key, account, and team writes return HTTP 413 with a size diagnostic.
Reduce record size without removing required access restrictions. The encoded size includes metadata.

The combined cached authorization bundle also has a 64 KiB limit.
The cache holds at most 1,024 bundles and 16 MiB of encoded policy. These limits do not measure total Go heap usage.

### Authorization recovery diagnostics

Read `GET /api/v1/admin/info` for this replica's `authorization` report.
It identifies the gateway-policy and identity-policy fences, observed revisions, refresh failures, and recovery codes.
Valid and invalid bundle counts cover cached callers only. The latest deadline is not permission for a particular caller.
The report reads bounded memory and cannot renew permission.

Use `GET /api/v1/admin/catalog/status` for catalog-authority diagnostics.
A verified local-operator console session can read these two endpoints while gateway policy is unavailable.
This access requires an unexpired session under the current local token. Token rotation ends access.

It permits no inference or mutation. Identity sessions and explicit bearer keys retain their normal policy checks.
These diagnostic reads do not consume inference budgets.

Revision refresh failure permits existing receipts only until their original deadlines.

| Recovery code | Action |
| --- | --- |
| `restore_authority_access_before_receipts_expire` | Restore access to the affected policy store. |
| `await_mutation_and_reverify` | Wait for the local policy mutation to finish, then verify current policy. |
| `reinitialize_authority_epoch` | Verify the authoritative store, then restart against its current epoch. |

Verify the intended store before restart. A diagnostic read cannot authorize an epoch transition.

### Initialize configured storage

Production keeps configuration in environment variables or a secret manager.
Set the storage, master-key, and provider values before the first start. Then
create the first named identity:

```bash
starport auth bootstrap --name "<key-name>"
```

[Production form of initialization](site/start/local-persistent.md#production-form-of-initialization)
gives the procedure. The command writes no local configuration file. It refuses
an identity repository that already holds an identity, and it refuses a clean
local root, because the first run of `starport dev` or `starport serve`
initializes that root. It prints the new gateway API key one time. Save the key
in a secret manager before you start the gateway.

If the key output fails, the command releases the initial identity and its
setup claim in one atomic step, and you can run the command again. Always check
the exit status. If a remote write has an uncertain result, the command prints
the generated key before it reports the storage error. Keep that key while you
examine the repository state.

## Inspect Configuration and Startup State

`starport config paths` shows each managed path. It reads the same
configuration as `starport serve`, and it creates no directory and opens no
database. It also reports the scheduler identity that the catalog runtime
directory retains, and its origin. It reads the ownership record and the
instance seed for this, and it takes no lock. [Inspect the paths](site/configure/paths.md#inspect-the-paths) gives
the `--json`, `--files`, `--inspect`, and `--legacy` reports.
[Locations of earlier releases](site/configure/paths.md#locations-of-earlier-releases)
gives the conditions under which Starport moves an earlier configuration and
catalog runtime. Startup and local initialization refuse a conflict with an
earlier location before they create replacement stores, and they keep the old
files.

One authority supplies the deployment-scope catalog settings of a gateway.
`STARPORT_CONFIG_MANAGEMENT` selects it:

| Value | Authority |
| --- | --- |
| `local` | The configuration file and the environment of each process. This is the default for Badger storage. |
| `shared` | One revision in the relational store, shared by each replica. This is the default for Valkey storage. |
| `external` | Like `local`. The effective report names an external controller that owns the file. |

Bootstrap values always stay local: the management mode, storage coordinates,
deployment and instance identity, node paths, listeners, trust roots, and the
master key. Node-scope catalog values, such as the workspace and state
directories, also stay local. The shared configuration namespace is the
deployment key prefix that `STARPORT_DEPLOYMENT_ID` derives. No setting
overrides it. [Shared management](site/configure/precedence.md#shared-management)
gives the full rule.

`starport config effective` shows each catalog setting with its semantic ID,
redacted value, scope, winning authority, and origin. It lists each local value
that lost to the shared revision with the `shared-authority` reason. Under
shared management it also reports the desired and applied revisions. Use
`--json` for the full report.

Under shared management, startup reads the stored head after the relational
store opens. Startup refuses in these conditions:

- No head exists for the deployment ID. The error names
  `starport config init --shared`. When the store holds heads for other
  deployment IDs, the error lists them. Make sure that the database does not
  serve another deployment before you initialize.
- The store is not available.
- The stored namespace is different from the namespace that the deployment ID
  derives. The error names the stored namespace and the deployment ID.
- The master key cannot open a sealed value. The error names the setting, never
  the value.

A revision seals `STARPORT_CATALOG_SOURCE_API_KEY` and
`STARPORT_CATALOG_SOURCE_TOKEN` with the master key. The checksum excludes
them, and reports show only their presence. No refusal falls back to local
deployment values. The gateway logs the namespace, the desired revision, the
applied revision, and the checksum before it reports ready.

After startup, each gateway reads the head every 30 seconds. A newer head
changes only the desired revision. The gateway keeps its applied revision until
it restarts. If the store becomes unavailable, the gateway keeps the applied
revision and reports it as retained. A changed file or environment value never
applies while the gateway runs.

Seed the first shared revision from the validated local deployment values, and
record an authority switch as a revision with an audit record:

```bash
starport config init --shared        # preview the namespace and checksum
starport config init --shared --yes  # write revision 1 and its audit record
starport config migrate --to shared
starport config migrate --to local --yes
```

A switch to `shared` seeds the revision from the local deployment values. A
switch to `local` records the final applied values and releases the shared
authority. A gateway under shared management then refuses to start.

`starport config apply` commits the complete explicit local deployment
configuration, credentials included, as the next revision. A value that the
local configuration omits returns to its default, so supply each intended
value. Refer to
[Change shared catalog settings](site/configure/precedence.md#change-shared-catalog-settings)
for the procedure.

```bash
starport config apply --operation "<operation-id>"
```

The apply commits the next revision in SQL. On Valkey storage it then writes
the applied policy record. It does not take the catalog refresh lease, so a
running gateway cannot block it. The next lease acquisition or renewal compares
the record. A gateway whose applied checksum is different cannot take or renew
the lease. A leader with another checksum loses the lease at its next renewal,
and the lease grant fences its in-flight publication. Its catalog status
reports `policy_mismatch`, and it continues to serve. Restart each gateway to
apply the new revision.

If the SQL commit succeeds and the record write fails, the error names the
operation. Repeat only the fleet phase:

```bash
starport config apply --resume "<operation-id>"
```

Each command prints the operation ID, and generates one when `--operation` is
absent. A reused operation ID with changed values refuses and commits nothing.
This includes a change to a source credential only: the checksum excludes
credentials, so the command compares the stored values. A retry with the same
values returns the earlier revision while that revision is the head, and it
refuses after a later revision. Use a new operation ID for each change.

To roll back, apply the previous values. The rollback is a new revision.

These commands change catalog deployment settings only. The configuration
routes can change only the source credentials of a shared deployment. Refer to
[Configuration operations](#configuration-operations).

`starport migrate runtime` moves the catalog runtime directory of a stopped
gateway in the phases `prepare`, `stage`, `publish`, and `complete`. Follow
[Move the catalog runtime directory](site/storage/migration.md#move-the-catalog-runtime-directory).
The explicit journal directory holds the Starmap recovery records and
`starport-runtime/<operation-hash>/catalog-binding.json`. The catalog KV store
keeps matching checkpoints under `catalog_migration:v1:`. Keep these records
and the source files until the migration and recovery procedure permits their
removal. A different catalog store cannot resume the operation, even when it
holds the same catalog generation.

Source acquisition uses the cache root of Starport, and the session cache
during development. The models.dev HTTP cache uses `models.dev/`, and its
managed Git checkout uses `sources/models.dev-git/`.
`STARPORT_CATALOG_ACQUISITION_SOURCES` selects the permitted provider and
metadata sources. An explicit empty value turns them all off.

[Inspect the configuration](site/configure/index.md#inspect-the-configuration)
gives what `config show`, `config validate`, and `config effective` read.
`starport doctor` loads configuration and Starmap facts and compiles the
configured adapter and catalog intersection. It opens no configured storage
and sends no provider inference request. A cloud identity or a secret reference
can reach its authentication network. Each command accepts `--json`, and a
failed check returns a nonzero exit status. Refer to
[CLI inspection commands](site/troubleshoot/recovery.md#cli-inspection-commands).

`starport doctor --probe` opens Badger or Valkey in read-only mode. It verifies
the current catalog generation and the gateway identity state. It never writes
storage and never returns a configured secret. After an unclean Badger stop,
the probe can need writable recovery, and it marks the storage and identity
checks as skipped. Start and stop `starport serve` cleanly, and then run the
probe again. Badger has no read-only mode on Windows, so on Windows the probe
also marks those checks as skipped. Use `starport serve` to verify the normal
writable startup.

### Configuration operations

The admin routes under `/api/v1/admin/config` read and save catalog settings.
[Console management](site/configure/console-management.md) gives the console
procedure, [Save a setting](site/configure/console-management.md#save-a-setting),
[Save refusals](site/configure/console-management.md#save-refusals), and
[Shared save checks](site/configure/console-management.md#shared-save-checks).
Each route needs the `admin` scope, except the three reads, which also accept
`admin:read`. [The catalog routes](#the-catalog-routes) lists them. Each
response uses `Cache-Control: no-store`.

The validate, test-connection, and save routes are writes. Each body names
`operation_id`, `deployment_id`, `expected_revision`, and `edits`. An edit maps
a field-save key, such as `catalog_source_api_key`, or a Starport variable name
to a value. A `null` value removes the setting. A write checks the origin, the
deployment, and the management mode before it reads a store or a file:

- A request with an `Origin` header must name the origin of the gateway. A
  cross-site request gets `403`.
- A console session write must send the `Origin` header.
- A `deployment_id` that does not name this gateway gets `403` with the
  `foreign_deployment` reason.
- External management refuses each write with `423`. Reads continue and name
  the external controller.

A save returns a receipt. `saved` is the revision that the save wrote, and
`applied` is the revision that this process serves. A gateway applies a saved
revision only at restart. A receipt that a process cannot apply states the
cause in `activation_error`. Read a receipt again at
`GET /api/v1/admin/config/operations/{operation_id}`.

| Answer | Cause |
| --- | --- |
| `200` | A new save, or an exact retry of a saved operation. The retry returns the original receipt. |
| `409` | `stale_revision`: the expected revision is not current. The refusal names the expected and current revisions. |
| `409` | `operation_conflict`: the operation ID already names a different change. |
| `409` | `busy` or `incomplete`: another writer holds the file, or a local save did not finish. The message names the next step. |
| `422` | `migration_boundary`, `policy_change`, or `invalid_edit`. |
| `423` | `external_management`. |
| `503` | `schema_behind` or `unavailable`. |

Under local management, the expected revision is the SHA-256 checksum of the
configuration file. The operation journal `.starport-config-operations.json`
next to the file lets a retry complete an interrupted save. The file manifest
lists the journal as `config-operation-journal`, and a backup captures it with
the configuration file.

Under shared management, the expected revision is the decimal head sequence. A
field save can change only `catalog_source_api_key` and `catalog_source_token`.
A change to the acquisition policy refuses with `policy_change`, so use
`starport config apply` for it. A save never migrates the relational schema.
When the store is behind this binary, the save refuses with `schema_behind`.
Start a gateway of this version to migrate the store, and then save again.

No response holds a credential. A sealed value shows only as a presence marker.
Audit records name the setting keys and the revision, never a value.

The effective report also names where a save writes and where the process
keeps its data:

| Field | Meaning |
| --- | --- |
| `target.kind` | `local-file`, `shared-revision`, or `external-controller`. The management mode selects it. |
| `target.path` | The local configuration file that a save rewrites. |
| `target.unavailable` | Why a local save refuses, for example more than one configuration file. Empty when a save can write. |
| `paths` | The effective directories and files, the deployment ID that a save names, and the origin of each path in `paths.origins`. |
| `storage` | One entry for each selected store (`kv`, `sql`, `blobs`): the `selection`, the `lifetime` (`process`, `local`, or `service`), and the local `location`. A service endpoint or credential never appears. |

### Read the Running Gateway

A running gateway states what it is and how it runs at one admin route:

```bash
curl --fail-with-body \
  -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
  "$STARPORT_URL/api/v1/admin/info"
```

The route needs the `admin` or `admin:read` scope. Each value comes from the
linker, the clock, or the loaded configuration. A field that the gateway cannot
know reads `unavailable`.

| Field | Meaning |
| --- | --- |
| `version`, `commit`, `build_time` | The release build stamp. A binary from a plain `go build` reads `dev` in all three. |
| `started_at`, `uptime` | When this process started, and how long it has answered, to the second. |
| `go_version`, `os`, `arch` | The toolchain and platform of the binary. |
| `storage.type`, `storage.relational` | The key-value store and the relational store that the process opened. |
| `files.backend` | Where stored file bytes go, or `not configured` when the deployment stores no files. |
| `telemetry.metrics` | Who can scrape `/metrics`: `on`, `admin`, or `off`. |
| `telemetry.traces` | The collector host, or `null` when traces stay off. The path and any credential never appear. |
| `telemetry.usage_export` | The export `kind` (`off`, `file`, or `http`) and the records that the sink `dropped`. |
| `guardrails.checks` | The guardrail names that configuration turned on. |
| `guardrails.pii_mode` | What a PII finding does: `redact` or `refuse`. |
| `guardrails.moderation_model` | The catalog model that the moderation check calls, or empty. |
| `retention.*_seconds` | The audit, file, and job asset retention windows. Zero means no expiry. |
| `webhooks` | The webhook summary. Refer to [Webhooks](#webhooks). |
| `authorization` | The authorization report of this replica. Refer to [Authorization recovery diagnostics](#authorization-recovery-diagnostics). |

The route never returns a configured secret, a provider credential, or a
receiver URL with its query string.

## Client Base URLs

Use these substitutions in existing clients:

| Client contract | Base URL | API key |
| --- | --- | --- |
| OpenAI | `$STARPORT_URL/v1` | A Starport gateway API key |
| OpenRouter | `$STARPORT_URL/api/v1` | A Starport gateway API key |

[Set the gateway address and key](site/api-compatibility/sdks.md#set-the-gateway-address-and-key)
gives the SDK examples. Each route reads its own scope:

- Chat needs `chat:write` or the `*` scope.
- Model discovery needs `models:read`.
- Embeddings need `embeddings:write`, `chat:write`, or the `*` scope.
- Reranking at `/v1/rerank` needs `rerank:write`. The scope stands alone,
  because a rerank request reads the documents of the caller.
- Image generation and image edits need `images:write`.
- Speech, transcription, and translation need `audio:write`.
- Video jobs need `videos:write` on each of their six routes.

A deployment with authentication disabled holds all of these scopes, so the
media routes answer an unauthenticated caller as the chat route does.
[Scopes](site/start/keys-and-roles.md#scopes) gives the full list.

## Agent Surface

`starport models search` and `starport models show` answer catalog questions
from the embedded catalog. They read no configuration and no network.
`starport agent setup` installs the embedded `SKILL.md` into a shared skills
root: an explicit `--dir` wins, then `$AGENTS_HOME/skills`, then
`~/.agents/skills`. Run the command again after a CLI upgrade. Refer to
[Search the embedded catalog](site/start/first-catalog-inspection.md#search-the-embedded-catalog)
and [Install the agent skill](site/start/first-catalog-inspection.md#install-the-agent-skill).

## Provider Configuration

Starmap owns the exact ID of each provider, its credential fields, its ordered
conventional environment names, its authentication profiles, its endpoint
templates, and its service metadata. Starport evaluates each catalog provider
against that contract. [Provider credentials](site/configure/provider-credentials.md)
gives the [credential sources](site/configure/provider-credentials.md#credential-sources),
the [order of the sources](site/configure/provider-credentials.md#order-of-the-sources),
and the procedures to
[share a credential with accounts](site/configure/provider-credentials.md#share-a-credential-with-accounts)
and to
[send environment credential requests to an approved origin](site/configure/provider-credentials.md#send-environment-credential-requests-to-an-approved-origin).

Starport checks `STARPORT_<PROVIDER>_<FIELD>` first, then the conventional
names of the catalog. For example, `STARPORT_OPENAI_API_KEY` comes before
`OPENAI_API_KEY`. An explicitly empty or invalid selected value stops
resolution.

`STARPORT_CREDENTIAL_SOURCES_ALLOW_STARMAP_FALLBACK=true` permits
`STARMAP_<PROVIDER>_<FIELD>` as the last inference fallback. The default is
`false`. Turn it on only when the acquisition account can also pay for
inference. An explicit inference reference comes before environment discovery.

A retained installation compares the earlier conventional-first selection with
the new selection before migration. Different complete credential profiles
block that provider until an operator selects explicit references or removes
the conflicting variables. Other providers stay available.

Accepted policy versions persist under
`<state-root>/credentials/inference/<instance-id>/`. These private records hold
owner and policy identifiers, not credential values. A restart keeps the
accepted decisions. An invalid record refuses initialization. Scratch
development mode uses a policy that it does not keep.

Request routing reads cached credential material. Credential resolution reads
policy files and secret sources. Initialization never selects or writes
provider inference credential material. Starmap catalog acquisition uses an
independent credential plane, and Starport never copies an acquisition
credential into an inference request.

### Automatic discovery and refresh

During startup, Starport resolves each provider from its ordered inference
profiles in the catalog. Material can come from a static environment value, an
explicit secret reference, or a default cloud credential chain that the catalog
declares. A profile with no authentication needs no material. A missing or
failed provider credential does not block other providers, account BYOK, or
gateway readiness.

The provider reconciler repeats this work every minute by default. Set
`STARPORT_CREDENTIAL_SOURCES_RECONCILE_INTERVAL` to another nonnegative
duration, or to `0s` to turn off interval reconciliation.
`STARPORT_CREDENTIAL_SOURCES_RECONCILE_TIMEOUT` bounds one source operation.

An administrator can read the state, which holds no secret, or start the same
reconciliation:

```bash
curl --fail-with-body \
  -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
  "$STARPORT_URL/api/v1/admin/providers"

curl --fail-with-body -X POST \
  -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
  "$STARPORT_URL/api/v1/admin/providers/refresh"
```

The status response keeps compiled adapter support, operator credential state,
and offering availability separate. It holds stable reason codes and no
credential material. The read needs the `admin` or `admin:read` scope. A manual
refresh returns revision numbers, whether the runtime changed, the configured
provider IDs, and a failure count. The refresh answers `200` also when a source
fails, so read `failure_count` and `failures`, not the status code. A manual
refresh and a scheduled refresh
that run at the same time share one operation. A request cancellation cancels
the wait of that caller and the source work that it owns.

Starport sends no billable provider request during discovery. A resolved
credential becomes `ready` before a provider accepts it. The first inference
result can change the credential state to an authentication, permission,
quota, or billing failure. Offering failures stay separate.

A running Starport process does not receive environment changes from another
process. Restart Starport after you change an environment value. File and
remote secret sources can return new material during a scheduled or manual
refresh.

### Direct secret sources

For each catalog field, Starport derives a product name such as
`STARPORT_OPENAI_API_KEY`. Add `_REFERENCE` to select a direct secret source:

```bash
export STARPORT_OPENAI_API_KEY_REFERENCE='aws-secrets-manager:starport/openai#api-key'
```

[Secret references](site/configure/secret-references.md) gives the
[reference grammar](site/configure/secret-references.md#reference-grammar), the
[file references](site/configure/secret-references.md#file-references), the
[failure behavior](site/configure/secret-references.md#failure-behavior), and the
[command wrappers](site/configure/secret-references.md#command-wrappers) for
Doppler, 1Password, and Infisical. An explicit reference comes before the
conventional and product environment values, and it fails closed by default.
`<NAME>_REFERENCE_FALLBACK_AMBIENT=true` permits ambient discovery only when
the direct source reports `not_configured`. A reference holds the resource
identity only, never the credentials of the secret store.

Vault uses its standard client environment, such as `VAULT_ADDR`,
`VAULT_TOKEN`, and `VAULT_NAMESPACE`. OpenBao uses `BAO_ADDR`, `BAO_TOKEN`, and
`BAO_NAMESPACE`.

Starport caches the result of a direct reference in memory and refreshes it
through the credential lifecycle. A cache hit does not contact the secret
store. By default, the next resolution after five minutes refreshes the
material. Set `STARPORT_CREDENTIAL_SOURCES_REMOTE_REFRESH_INTERVAL` to a
different positive duration. Starport never logs or serializes the material.

Stored account and shared credentials use a separate managed memory cache. A
warm read does not fetch encrypted records or derive encryption keys. A
background refresh checks record revisions and shared grants, and an unchanged
record reuses its decrypted material. A local change revokes the existing
handles. Each handle keeps its original validity deadline after a refresh. The
gateway checks validity before it applies credentials and before the HTTP
attempt.

Configure these limits with the `STARPORT_CREDENTIAL_SOURCES_MANAGED_` prefix:

| Suffix | Default | Purpose |
| --- | --- | --- |
| `ENTRIES` | `1024` | Maximum resident selections |
| `SECRET_BYTES` | `16777216` | Maximum retained credential field bytes |
| `CONCURRENT_LOADS` | `4` | Maximum simultaneous source loads |
| `TENANT_CONCURRENT_LOADS` | `2` | Maximum simultaneous loads for each account scope |
| `VALIDITY` | `5s` | Maximum age of a validated record snapshot |
| `LOAD_TIMEOUT` | `4s` | Deadline for one source load, including key derivation |
| `IDLE` | `1m` | Retention limit for unused selections |
| `REFRESH_INTERVAL` | `1s` | Background refresh scan period |

All limits must be positive. Validity cannot be more than five minutes. The
load timeout and the refresh interval must be shorter than the validity. The
idle retention must cover the validity. The tenant concurrency cannot be more
than the global concurrency. A capacity refusal is retryable and does not
select another credential role. A disconnected replica refuses expired
selections until it reads current storage.

Vertex AI needs a project ID, one location, and Google Application Default
Credentials:

```bash
export GOOGLE_CLOUD_PROJECT="<project-id>"
export GOOGLE_CLOUD_LOCATION="us-central1"
```

Azure OpenAI needs a resource base URL. This value selects Azure
`DefaultAzureCredential`:

```bash
export AZURE_OPENAI_ENDPOINT="https://<resource-name>.openai.azure.com"
```

Set `AZURE_OPENAI_API_KEY` to select the static API key profile of the catalog.
Without that key, Starport uses the `azure-default` profile of the catalog, and
it refreshes the bearer tokens before expiry. A request cancellation also
cancels credential acquisition.

Ollama uses the catalog default `OLLAMA_BASE_URL` when the environment does not
set it.

Only offerings from the active Starmap generation and the configured adapters
are routable. A Starmap acquisition failure does not add a static model list.

### Credential sources and readiness

Three sources can pay for a request: an `environment` credential and a
`shared` credential belong to the operator, and a `byok` credential belongs to
an account. Only the last is BYOK. An environment credential cannot change over
HTTP, because it lives in the process that the operator started.

The chat composer, the compare view, and each model page state the chat
readiness of the model:

- `ready`: a provider that serves the model for chat completions holds a usable
  operator credential. The statement names that provider.
- `no credential`: no such provider holds one.
- `not known`: the key cannot read `GET /api/v1/admin/providers`.

Readiness counts operator credentials only, so an account BYOK credential does
not make a model ready. The models list keeps each catalog model, also a model
with no usable credential.

An account `credential_strategy` sets the order: `operator_first` (the
default), `byok_first`, or `byok_only`. A gateway API key can narrow the
strategy of its account with `provider_credential_strategy` in its metadata,
and Starport refuses a key that would widen it. With `byok_only`, the external
missing-credential error is the same whether an operator credential exists or
not.

Starport advances to the next source only when material is not configured, or
when the provider reports an authentication, permission, quota, billing, or
rate-limit failure. A timeout, a cancellation, and an internal failure are
terminal. Each advance uses the existing total attempt budget. It creates no
provider-health failure and no hidden retry budget, and a failure of the own
BYOK credential of an account never moves shared provider state.

Each usage record names the source that paid, as `credential_source`.

`STARPORT_CATALOG_ACQUISITION_ENABLED` and
`STARPORT_CATALOG_ACQUISITION_INTERVAL` control Starmap provider observation.
They update catalog facts and do not control inference credential
reconciliation. Put reviewed account facts, such as Azure deployment names and
local Ollama model mappings, in `STARPORT_CATALOG_WORKSPACE_PATH`. Those facts
enter a durable Starmap generation before Starport makes the adapter routable.

`STARPORT_<PROVIDER>_INFERENCE_BASE_URL` sends the inference requests of one
provider to an approved origin. It applies only to environment credentials.
Shared and account BYOK credentials always go to the catalog origin. The
setting does not apply to a provider whose endpoints use catalog bindings, such
as Azure OpenAI or Ollama. Startup reads the setting one time, and a catalog
refresh does not change the approved origin.

## Catalog Configuration

Starport reads one connected Starmap runtime. A deployment names one source
kind. Starport validates each new generation that the runtime holds against its
own routes, and the accepted head advances under a lease epoch.
[Catalog source topologies](site/architecture/topologies.md) maps the
topologies onto the settings below, and
[Starport deployment topologies](DEPLOYMENT-TOPOLOGIES.md) gives the sizing
notes.

The five source kinds are `public`, `github`, `starmap`, `file`, and
`embedded`. A private source never falls back to the public channel. The
selected kind reaches Starmap exactly as the operator named it, and startup
fails before it reads another source.

Catalog-acquisition credentials stay separate from inference credentials.
`STARPORT_CATALOG_SOURCE_API_KEY` speaks the Starmap protocol, and
`STARPORT_CATALOG_SOURCE_TOKEN` reads a GitHub release. Neither one pays a
provider. Configuration inspection redacts both values and the source URL.

Under shared management, the deployment-scope catalog settings come from the
shared revision. `starport config apply` commits the complete explicit local
deployment configuration as the next revision, so supply each intended value.
Refer to
[Change shared catalog settings](site/configure/precedence.md#change-shared-catalog-settings).

### Catalog acquisition credentials

Provider acquisition reads the checked configuration sources that the loader
selects. It checks `STARPORT_CATALOG_<PROVIDER>_<FIELD>`,
`STARMAP_<PROVIDER>_<FIELD>`, `STARPORT_<PROVIDER>_<FIELD>`, and then the
conventional names of the catalog. An explicit empty or invalid selected value
stops the fallback. Inference credentials and account BYOK records stay
outside this resolver.

Select a secret source with `STARPORT_CATALOG_<PROVIDER>_<FIELD>_REFERENCE`.
For example, `STARPORT_CATALOG_OPENAI_API_KEY_REFERENCE=env:CATALOG_OPENAI_KEY`
selects a deployment environment value, and a `file:` reference selects a
private secret file. Direct secret managers use the Starmap acquisition
reference formats. An unavailable selected reference stops acquisition for that
provider. The matching `_REFERENCE_FALLBACK_AMBIENT=true` setting permits a
fallback only when the source reports no configured value. It does not permit
a fallback after an authentication, validation, or revocation error.

A persistent installation keeps policy records under
`<state root>/credentials/catalog/<instance ID>`. The file inventory reports
this directory as `credential-policy` with owner-only access. On upgrade,
different old and new credential profiles cause a conflict for that provider.
An explicit catalog reference or the removal of the conflicting variable
resolves the conflict. The policy records keep the acceptance across a restart
and hold no credential values. A development session uses the current policy
and keeps no policy history.

### The catalog settings

| Name | Default | Valid values | Interactions |
| --- | --- | --- | --- |
| `STARPORT_CATALOG_SOURCE` | `public` | `public`, `github`, `starmap`, `file`, `embedded` | `starmap` and `file` each need a source URL. Another value fails startup. |
| `STARPORT_CATALOG_SOURCE_URL` | empty | Safe source endpoint, or the file identity for the `file` kind | Required for `starmap` and for `file`. The `public`, `github`, and `embedded` kinds refuse it, and startup fails with `does not apply to the selected source kind`. A non-loopback endpoint uses HTTPS with a valid certificate chain, and it holds the versioned path, normally `/api/v1`. For a `file` source, use an absolute path, or set `STARPORT_RELATIVE_PATH_BASE=config` to anchor a relative path under the configuration root. |
| `STARPORT_CATALOG_SOURCE_API_KEY` | empty | Starmap protocol credential | Starport sends it as `Authorization: Bearer <key>` to a `starmap` source. It is not a provider inference credential. When the source answers `401` or `403`, the subscription stops. Correct the key and restart the gateway. |
| `STARPORT_CATALOG_SOURCE_REPOSITORY` | `agentstation/starmap` | GitHub repository | Read by the `public` and `github` kinds. |
| `STARPORT_CATALOG_SOURCE_CHANNEL` | `catalog/v2` | Attested channel name | Read by the `public` and `github` kinds. |
| `STARPORT_CATALOG_SOURCE_SIGNER_WORKFLOW` | empty | Expected GitHub workflow identity | An empty value selects the publisher preset. |
| `STARPORT_CATALOG_SOURCE_TOKEN` | empty | GitHub API token | A personal access token moves requests from 60 an hour for each IP address to the 5,000 an hour of the token's user, which app requests for that user share. It also reads a private repository. |
| `STARPORT_CATALOG_SOURCE_POLL_INTERVAL` | `1h` | Nonnegative duration | Each polling hop adds one interval to the freshness age. A push hop adds none. A value of `0` with a source that reports no changes runs no source worker, so no automatic read occurs. |
| `STARPORT_CATALOG_SOURCE_STARTUP_POLICY` | `prefer_source` | `prefer_source`, `require_source`, `require_authority`, `prefer_local` | `prefer_source` starts on the embedded baseline and adopts the source at the first successful read. `require_source` fails startup when the instance has no source state. With automatic source reads off, each instance, a follower too, needs retained source state. With automatic reads on, an instance that holds or takes the refresh lease reads the source one time at open, and a failed read fails startup even with retained state. A follower that does not get the lease skips that read. A generation pin skips the check. `require_authority` keeps diagnostics available and requires current authority permission before new inference. `prefer_local` starts from the retained catalog, or from the embedded baseline when no catalog is retained. It does not stop the source worker. With the default `STARPORT_CATALOG_SOURCE_REFRESH_MODE=automatic`, the worker reads the source after the startup spread when the retained source layer is missing or old. It then reads at each poll interval, or when the source reports a change. Set `STARPORT_CATALOG_SOURCE_REFRESH_MODE=manual` to apply a source generation only on an explicit refresh. |
| `STARPORT_CATALOG_SOURCE_AUTHORITY_ID` | empty | Stable authority identity | Required with `require_authority`. Rejected with another startup policy. The source must be `starmap` and acquisition must be off. |
| `STARPORT_CATALOG_SOURCE_POLICY_ID` | empty | Stable policy identity within the authority | Required with `require_authority`. Rejected with another startup policy. Both identities must exactly match the configured upstream authority. |
| `STARPORT_CATALOG_SOURCE_MAX_AGE` | `6h` | Nonnegative duration | The served-catalog age at which this instance counts its catalog as stale. A negative value fails startup. The runtime grades the channel `warn` above this age and `critical` above five thirds of it. The default gives `6h` warn and `10h` critical. |
| `STARPORT_CATALOG_SOURCE_MAX_HOPS` | `8` | Positive integer | Bounds the publication chain of a `starmap` source. Zero fails startup. |
| `STARPORT_CATALOG_ACQUISITION_ENABLED` | `true` | `true`, `false` | A false value stops scheduled acquisition only. The source refresh worker continues to read the source. Set `STARPORT_CATALOG_SOURCE_REFRESH_MODE=manual` to stop automatic source reads too. An explicit refresh can still run the permitted acquisition sources. To observe no provider at all, also set `STARPORT_CATALOG_ACQUISITION_SOURCES=` to an explicit empty value. Offline mode and internal authority continue to restrict explicit acquisition. |
| `STARPORT_CATALOG_ACQUISITION_INTERVAL` | `4h` | Nonnegative duration | `0s` means one observation at startup and no repeat. It has no effect while acquisition is off. |
| `STARPORT_CATALOG_WORKSPACE_PATH` | empty | Directory path | Holds the catalog files that an operator supplies. It is never the state directory. |
| `STARPORT_CATALOG_STATE_DIR` | empty | Directory path | Names the process-local runtime state root. An empty value resolves to `<state>/catalog/runtime/<instance>`, where `<state>` is the platform state directory and `<instance>` is `STARPORT_INSTANCE_ID` (default `default`). The [path reference](site/configure/paths.md) gives the roots of each platform. Startup refuses a value equal to the workspace path. |
| `STARPORT_CATALOG_STARTUP_SPREAD` | `15m` | Nonnegative duration | Spreads the first source read of a fleet, so that many instances that start together do not ask at one moment. |
| `STARPORT_CATALOG_TRANSFER_IDLE_TIMEOUT` | `2m` | Positive duration | Ends a transfer that stops making progress. It does not bound a stream subscription. |
| `STARPORT_CATALOG_TRANSFER_MAX_DURATION` | `60m` | Positive duration | Bounds one complete body transfer. Zero fails startup, because a transfer with no bound never ends. |
| `STARPORT_CATALOG_REFRESH_TIMEOUT` | `0s` | Nonnegative duration | An added limit on one refresh run. `0s` adds no limit, and the two transfer bounds alone end a run that does not progress. |

### Internal authority qualification

The `require_authority` policy binds catalog permission to one authority and
policy identity. An embedded catalog can supply diagnostics at cold startup,
but it cannot give inference permission. Cached responses and each new
provider attempt need permission for the accepted catalog. An admitted stream
can finish after permission expires or after a known withdrawal. New requests,
retries, queued batch lines, and cache delivery need current permission.

A completed catalog operation reports `permission_at_completion`. Its
`new_attempts_allowed` field records the catalog permission when the operation
ended. Credentials, budgets, and routing rules can still refuse an attempt. Its
`admitted_streams_may_finish` field reports that a catalog withdrawal does not
cancel admitted streams. These fields also appear after a failed replacement
that keeps catalog metadata. They describe the completed operation. Read the
current catalog status for the current permission.

Starport permits at most four current, retained, or prepared runtime
generations. An update that reaches this limit reports
`runtime_generation_capacity` before durable catalog acceptance. Retained
requests can finish. Retry the update after a retained request releases its
generation. A permission withdrawal still blocks new inference while the
replacement waits for capacity.

Authority mode needs current permission and qualified clock evidence before it
permits inference. The permission clock is disabled by default. Select
`native` only after you qualify the host time service and its error bounds.
Starmap validates those bounds and owns the background monitor. Startup and
shutdown manage that monitor with the catalog runtime.

A failed observation clears the cached clock evidence. Diagnostics stay
available while new inference waits for valid permission and clock evidence.
Permission checks read the cached sample and the elapsed counter. They do not
query the time service.

All clock settings belong to one node and need a restart after a change. The
loader reads the same names with a `STARMAP_` prefix as fallback aliases.
Process environment values come before file values. Within each source, the
`STARPORT_` name comes before its `STARMAP_` alias. An explicit empty value
does not select an alias. A change of the catalog source does not change the
clock settings.

| Name | Default | Required bound in native mode |
| --- | --- | --- |
| `STARPORT_CATALOG_PERMISSION_CLOCK_SOURCE` | `disabled` | `disabled` or `native` |
| `STARPORT_CATALOG_PERMISSION_CLOCK_REFRESH_INTERVAL` | unset | Positive duration below half the maximum age |
| `STARPORT_CATALOG_PERMISSION_CLOCK_MAX_AGE` | unset | Positive duration, at most five minutes |
| `STARPORT_CATALOG_PERMISSION_CLOCK_MAX_DRIFT_PPM` | unset | Positive counter rate error below one million parts per million |
| `STARPORT_CATALOG_PERMISSION_CLOCK_COUNTER_UNCERTAINTY` | unset | Positive counter reading error, at most thirty seconds |
| `STARPORT_CATALOG_PERMISSION_CLOCK_WINDOWS_MAX_SOURCE_AGE` | unset | Windows synchronization age, positive and at most one day |
| `STARPORT_CATALOG_PERMISSION_CLOCK_WINDOWS_MAX_SOURCE_DRIFT_PPM` | unset | Windows source rate error, positive and below one million parts per million |
| `STARPORT_CATALOG_PERMISSION_CLOCK_WINDOWS_SOURCE_UNCERTAINTY` | unset | Additional Windows source error, positive and at most thirty seconds |

Windows needs all three Windows bounds. Other supported hosts can accept a
complete Windows profile in shared configuration. Configuration validation does
not prove the declared bounds. The deployment must qualify its time service.

### The removed catalog settings

One connected runtime reads one source, so the names that selected a remote
publication and a separate local refresh schedule have no meaning. A removed
name has no runtime alias. Startup fails and names the replacement.

| Removed name | Replacement | Reason |
| --- | --- | --- |
| `STARPORT_CATALOG_REFRESH_ON_START` | `STARPORT_CATALOG_SOURCE_STARTUP_POLICY` | The source startup policy and `STARPORT_CATALOG_SOURCE_REFRESH_MODE` decide the startup source read. An offline network mode or a generation pin prevents it. |
| `STARPORT_CATALOG_REFRESH_INTERVAL` | `STARPORT_CATALOG_ACQUISITION_INTERVAL` | Provider observation owns its own schedule. |
| `STARPORT_CATALOG_REMOTE_URL` | `STARPORT_CATALOG_SOURCE_URL` | One source setting replaces the local and remote choice. |
| `STARPORT_CATALOG_REMOTE_API_KEY` | `STARPORT_CATALOG_SOURCE_API_KEY` | One source setting replaces the local and remote choice. |
| `STARPORT_CATALOG_REMOTE_ACTIVATION_INTERVAL` | `STARPORT_CATALOG_SOURCE_POLL_INTERVAL` | The source reports a new publication instead of a poll loop. |

### The workspace and the state directory

The workspace holds the catalog files that an operator writes and reviews.
[The catalog workspace](site/configure/paths.md#the-catalog-workspace) gives
its layout. The state directory holds the state that the connected runtime
keeps: the layer store, the instance identity seed, and the source discovery
record. Two processes that share a seed derive one instance identity. The fleet
lease refuses the second one only while the first holds the lease. Keep the state directory on local disk, one
directory for each process. It is never the workspace path and never a shared
volume.

A process with no home directory cannot resolve its paths and refuses to start.
Set `STARPORT_HOME` to give it one root. A scratch development gateway keeps
its catalog state in the session scratch directory and removes it on exit.

### Generation procedures

Starport keeps two pointers over shared immutable generation records. One
names the newest generation that the runtime holds. The other names the
accepted head: the newest generation that passed the complete Starport route,
connector, and credential transaction. A refused generation leaves the accepted
head in place, so the routes, the connectors, and the response-cache identity
do not change.

Read the accepted head and the validation state at
`GET /api/v1/admin/catalog/status`.
`route_validation.accepted.generation_id` names the accepted head that this
gateway routes on. `route_validation.state` reads `unknown`, `pending`,
`accepted`, or `rejected`. `route_validation.candidate` names the newest
generation that the runtime holds, and `route_validation.rejected` names the
refusal.

[Refresh the catalog and read the run](site/operate-starport/catalog-updates.md#refresh-the-catalog-and-read-the-run)
gives the refresh procedure, and
[The refresh run](site/operate-starport/catalog-updates.md#the-refresh-run)
gives the run states. `POST /api/v1/admin/catalog/refresh` answers `202` with
the run, and a second caller joins the run in progress. The file reload
below has three limits:

- A generation pin remains set. The runtime refuses each catalog change until
  you replace or clear the pin.
- The `require_authority` policy needs a `starmap` source, so startup refuses
  a `file` source under that policy.
- Another replica holds the refresh lease. A follower cannot run the refresh.

[The generation pin](site/operate-starport/catalog-updates.md#the-generation-pin)
gives the rollback procedure. `STARPORT_CATALOG_GENERATION_PIN` names a
retained generation, and the runtime serves that generation.
`STARPORT_CATALOG_SOURCE=embedded` only selects the catalog in the binary as
the source input. It does not pin a generation, and acquisition keeps its own
schedule. To load a saved payload, set `STARPORT_CATALOG_SOURCE=file`, point
`STARPORT_CATALOG_SOURCE_URL` at the payload, restart, and start a refresh.
Both settings have deployment scope. Under shared management, write them as
the next shared revision with `starport config apply`, and give the payload as
an absolute path, because a shared revision refuses a relative `file` path.
The gateway serves the earlier accepted head until a refresh accepts the
payload. With `require_source` and automatic reads, the lease holder reads the
payload at startup, and a failed read stops startup. After each change, a new
`route_validation.accepted.generation_id` is not enough proof, because a
settings change also changes the ID. Check a known fact of the payload, as
[Set up an air-gapped mirror](site/operate-starmap/imports-and-mirrors.md#set-up-an-air-gapped-mirror)
shows.

To check the durable accepted generation, run `starport doctor --probe`. It
opens the configured storage in read-only mode and reads that generation with
no source request. When Badger needs recovery, or when the platform has no
read-only Badger inspection, it skips the storage checks. A plain
`starport doctor` opens no storage. In these two cases, the command checks the
catalog in the binary, or in the workspace path when one is set.

### Baseline promotion

[Promote the fleet baseline](site/operate-starport/catalog-updates.md#promote-the-fleet-baseline)
gives the procedure, the operation ID rules, the wait, and the recovery from a
timeout. Promotion needs Valkey and PostgreSQL storage. Before the first
gateway starts, the fleet has no head. Then `baseline-status` exits with status
`0` and reports `"promotable": false`, `"head_revision": 0`, empty `packaged`
and `retained` values, and a `refusal` that says that the fleet has no head.
The text below gives the reference details of `promote-baseline`.

The operation ID binds the deployment, the expected head revision, and the
packaged generation ID. The leader also accepts the head before its own
takeover republication. Without `--expected-revision`, the leader accepts the
head that it observes. Progress lines go to the error stream, so the `--json`
output contains only the receipt.

The command writes a receipt:

| Field | Meaning |
| --- | --- |
| `operation_id` | The operation ID that you gave. |
| `deployment_id` | The fleet deployment. |
| `status` | `applied` or `refused`. |
| `previous` | The `generation_id`, `checksum`, and `revision` of the retained head before the promotion. |
| `promoted` | The `generation_id`, `checksum`, and `revision` of the promoted head. |
| `inert_removals` | The retained removal targets that match nothing in the promoted catalog. |
| `refusal` | The reason for a refusal. It is empty for an applied promotion. |
| `actor` | The operating system account that ran the command. |
| `created_at` | The time of the receipt. |

The receipt contains no credential and no connection string. An `applied`
receipt means that the promoted head passed fleet acceptance at a higher
revision. Each gateway replays the new head from memory and continues to
admit requests during the operation.

A `refused` receipt does not change the retained baseline, and the command
exits with status `1`. The fleet keeps a refused receipt only in the request
record for 5 minutes. These conditions cause a refusal:

- The leader runs a different packaged generation. The refusal names the
  generation of the leader and the generation of the request. Finish the
  gateway upgrade, or run the command with the binary of the leader. Then
  retry with the same operation ID.
- The fleet head is not at the expected revision. Read `baseline-status`
  again before you choose a new operation ID.
- The packaged baseline is not promotable. The refusal gives the reason.
- The operation ID already has a receipt for a different deployment, packaged
  generation, or expected revision. Use a new operation ID.

A retry with the same operation ID after a refusal records the request
again, and the leader evaluates it again. A retry with the same operation ID
and the same binding after an applied promotion returns the stored receipt.
It does not promote again. The fleet stores the applied receipt in shared
storage under the deployment. Backups do not include receipts.

If the leader stops before it writes the outcome, the request stays pending,
and the next leader executes it. If the publication lease moves to another
gateway during the execution, the old leader writes no outcome. The request
stays pending, and the new leader executes it. If the command or its host
stops before the command reads the outcome, you have no receipt. Then run `baseline-status`.
When the `retained` generation equals the `packaged` generation, the
promotion applied. A retry with the same operation ID also returns the stored
receipt.

### The catalog routes

| Route | Scope | Meaning |
| --- | --- | --- |
| `GET /api/v1/catalog` | `models:read` | The allowlisted reader summary. |
| `GET /api/v1/catalog/discovery` | `models:read` | Permitted model and offering membership, including entries without ready adapters. |
| `GET /api/v1/catalog/changes` | `models:read` | Permitted changes between accepted generations. |
| `GET /api/v1/admin/catalog/status` | `admin` or `admin:read` | The complete operator view. |
| `POST /api/v1/admin/catalog/refresh` | `admin` | Start one refresh run. |
| `GET /api/v1/admin/catalog/refreshes/{run_id}` | `admin` or `admin:read` | Read one run. |
| `DELETE /api/v1/admin/catalog/refreshes/{run_id}` | `admin` | Cancel one run. |
| `GET /api/v1/admin/config/schema` | `admin` or `admin:read` | The catalog setting descriptors, without values. |
| `GET /api/v1/admin/config/effective` | `admin` or `admin:read` | The redacted effective configuration of this process. |
| `POST /api/v1/admin/config/validate` | `admin` | Check a field save. It writes nothing. |
| `POST /api/v1/admin/config/test-connection` | `admin` | Probe the catalog source with the edits applied. |
| `POST /api/v1/admin/config/save` | `admin` | Save a field change and return its receipt. |
| `GET /api/v1/admin/config/operations/{operation_id}` | `admin` or `admin:read` | Read the receipt of one save. |

The safe summary is an allowlist, not a redaction. It holds the generation
identity, the age, the usable verdict, the freshness grade, the source kind,
the fallback verdict, the provider and model counts, and the next update time.
It holds no source address, no source identity, no publication chain, no lease,
no run identifier, and no failure reason. Those values go only to the admin
status route. A gateway with no catalog answers the safe route with a sanitized
`503`.

The discovery route uses one accepted generation and the current key and
account policy. A missing provider credential does not remove a permitted
entry. The route returns model names and descriptions, offering identities,
declared operations, lifecycle, availability, and the current routable
operations. A routable operation does not prove permission or a usable
credential for the caller, and the credential readiness stays `unknown`.

Discovery does not contact providers or secret managers. It loads the identity
records again before projection and before delivery. A policy change, an
unreadable identity record, or an authority withdrawal causes a sanitized `503`
response with no catalog facts. Responses use `Cache-Control: no-store`. The
compatibility model lists keep their membership contract.

Reader summaries count the permitted providers with accepted offerings and the
permitted routable model definitions. The change feed filters model IDs,
offerings, and prices through the current caller permissions. The feed omits
historical records outside the current permitted membership, including removed
private records. Use the discovery snapshot to reconcile the current
membership. The `semantically_equal` field of the feed reports whether its
listed changes are empty. A generation mismatch produces a sanitized `503` with
`Retry-After: 30`.

Canonical aliases use the retained request generation. An active alias resolves
to its current canonical target, and model details return that target ID. The
caller still needs permission for the target. Permission for an alias spelling
alone does not give access to the target. An explicitly removed alias returns
`404` with `not_found_error` for model details in both API families. OpenAI
puts the reason in `error.type`. OpenRouter uses `error.metadata.error_type`
and a numeric `error.code`.

The removal of an alias affects new requests. A retained request snapshot keeps
its earlier mapping, subject to current authority checks. Aliases do not expire
with time. Starport refuses activation when a canonical alias conflicts with an
exact provider route.

### Freshness alert rules

An alert reads the freshness grade of the server. The `freshness.catalog`
field grades the generation time of the catalog that the Starmap runtime
holds. It does not grade the accepted head. If Starport refused the newest
generation (`route_validation.state` is `rejected`), the grade can be
`current` while an older accepted head routes. The
`freshness.channel` field grades the propagated channel time. With no channel
time, it grades the generation time. [Freshness alerts](site/operate-starport/catalog-updates.md#freshness-alerts)
gives the alert rules and the action for each one.

## Storage Modes

[Storage backends](site/storage/backends.md) gives the
[Badger settings](site/storage/backends.md#badger-settings), the
[Valkey settings](site/storage/backends.md#valkey-settings), and the
[shared recipe](site/storage/backends.md#the-shared-recipe). Badger is the
default for one process. Stop Starport before you copy a Badger directory for
backup or restore, and keep the directory on persistent storage.

A persistent configuration sets `STARPORT_STORAGE_BADGER_SYNC_WRITES` to `true`
by default. An explicit `false` stays in effect and causes a startup warning
about the loss of acknowledged writes after a host failure. Check this setting
when you upgrade an installation that used the earlier asynchronous default.
Scratch development mode uses memory and reports that synchronous disk writes
are off. Memory and read-only modes start no background value-log collection.
The engine capacities do not promise recovery after a host power loss.

A shared deployment needs Valkey, PostgreSQL, and shared object storage for
file bytes. Valkey with local SQLite or local file bytes fails configuration
validation. Valkey cluster mode is not supported.

Set `STARPORT_DEPLOYMENT_ID` to the same identity on each replica of one
deployment. Durable keys and notification channels include that encoded
identity and a schema version. A change of the identity selects different
storage. It does not rename or migrate the existing records.

Adopt a populated shared deployment only through
[Populated adoption in place](RECOVERY.md#populated-adoption-in-place). Fence
each writer before the adoption. A caller string or a captured control is not a
fence. A database number or a key prefix does not isolate service memory,
eviction, persistence, or failure.

Supply `STARPORT_STORAGE_VALKEY_PASSWORD` from the deployment secret source.
The username and password fields can supply values that the URI does not hold.
A URI value and a field value that conflict fail configuration validation, and
the message shows neither value. TLS always verifies the server identity. URI
query options and fragments are not valid. A plaintext endpoint needs a
loopback host or `STARPORT_STORAGE_VALKEY_ALLOW_INSECURE=true`.

The adapter does not retry a failed command, so a failed write can have an
unknown result. Use the recovery procedure of the operation that owns the
write before you send the change again. Apply the backup, access-control, and
failover procedures of the Valkey service. The optional response cache needs a
service that is separate from durable KV.

Follow the [fresh fleet initialization procedure](FLEET_INITIALIZATION.md)
before the first shared catalog startup. An existing or restored deployment
needs migration or recovery instead.

## File Storage

[Files](site/api-compatibility/files.md) gives the routes, the scopes, the
purposes, the upload limits, and the `expires_after` fields. The file record
goes to the configured `KVStore`, and the bytes go to a separate backend.
[Blob settings](site/storage/backends.md#blob-settings) gives the backend
settings.

`STARPORT_SERVER_MAX_REQUEST_SIZE` does not apply to `POST /v1/files`.
`STARPORT_FILES_MAX_UPLOAD_BYTES` limits the complete multipart body, which
includes the form fields and the file. An account and a gateway API key can
each set `stored_bytes`, and the lower value applies. A stored-byte limit is a
level, not a rate: an upload increases it, a delete decreases it, and no
interval resets it.

Each file has a durable byte claim in the same KV store as its metadata.
Cleanup releases that claim one time, after the blob backend confirms the
retirement. Concurrent cleanup and lost acknowledgments cannot release the
capacity of another file. A failed release keeps the deleting record for the
next sweep. An abandoned preparation can hold capacity for ten minutes, and
recovery then closes its unattached claim. Missing or invalid accounting state
refuses new uploads. Do not delete quota keys to get capacity back.

File schema 5, batch schema 5, and byte-accounting schema 2 need a coordinated
migration. [Production status](PRODUCTION-STATUS.md) gives the limits that
remain.

File bytes use immutable publication in the `retained-v1` blob namespace. An
exact retry verifies the existing content. Cleanup replaces the live content
with a permanent retirement marker, also when no content exists yet. A lost
retirement acknowledgment keeps the file record and the byte claim for
recovery. Each cleanup pass handles at most 256 records and keeps its
continuation.

Include the retirement markers in backups. Do not apply object expiration or
manual deletion to current objects in `retained-v1`. When a marker goes, an
old writer can create the content again. File payload quotas do not include
marker overhead, filesystem staging, incomplete multipart uploads, or
noncurrent object versions. Budget and monitor these backend costs separately.
Starport cannot reclaim markers yet. A time limit alone does not prove that an
old writer cannot continue.

The shared backend needs conditional creation on `PutObject` and on
`CompleteMultipartUpload`. It uses a real retirement object, because an S3
delete marker permits conditional creation. Local tests cover a versioned
MinIO bucket only. Other S3 services and staging recovery are not yet measured.

Before a new file allocation or a video dispatch, an object-store client runs
one bounded probe. The probe checks single-part and multipart creation, the
retained content, and the refusal to replace a retirement marker. The
constructor does not probe the bucket. Gateway readiness and text requests do
not depend on the probe. A successful result stays in process memory for that
client, and concurrent first requests share one probe. A failed probe refuses
the file and video requests with HTTP 503 and a storage-capability message,
and it permits a new probe after one second. The logs keep the cause. Repair
the endpoint permissions or the conditional-write support, and then restart,
so that the client checks the backend again.

The probe writes small objects and keeps up to four identities for each
attempt. Keep their retirement markers. Configure the cleanup of incomplete
multipart uploads for interrupted probes. The probe uses a small final part,
which has no minimum size under the S3 multipart contract. Refer to
[Amazon S3 limits](https://docs.aws.amazon.com/AmazonS3/latest/userguide/qfacts.html).
A successful probe does not prove physical erasure, backups, each server
behind a load balancer, or future availability.

## Reranking

[Reranking](site/api-compatibility/embeddings-and-ranking.md#reranking) gives
the request fields, the responses, and a procedure. `POST /v1/rerank` and
`POST /api/v1/rerank` both need the `rerank:write` scope, and no other scope
gives that access. The usage record holds `search_units` with the token counts.

Starmap owns the `rerank` operation, the offerings, and the price. An offering
states its billing basis: `search-unit` (for example Cohere) or `token` (for
example Voyage). An offering with no price in the unit that it bills loses its
rerank operation before planning, because a zero cost would let an account
rerank without a limit.

Two budget checks apply before the provider call:

- A precheck uses the lowest search unit price in the generation, because the
  planner selects the offering after it. The precheck refuses a request that
  the budget cannot pay at that price.
- After the planner selects an offering, the router calculates a token bound
  from the query, the documents, and the offering limits. With a spend budget,
  the router also values that bound at the offering price and reserves it. When
  the budget cannot hold the bound, the router refuses the attempt before
  dispatch. This check also applies to a token-billed offering.

When a budget needs spend admission and the selected offering has no known
valuation, the router refuses the attempt.

## Document Parsing

[Document parsing](site/api-compatibility/document-parsing.md) gives the
`file-parser` plugin, the two engines, the limits, and the usage fields. The
`native` engine reads the text layer in the gateway process and reaches no
network address. The `recognition` engine sends the document to a model that
serves the `documents-recognition` operation.

Starmap owns the `documents-recognition` operation, the billing basis, and the
prices. Each offering declares `billing.recognition.basis` as `pages` or
`tokens`, and `/api/v1/models` shows this value with the prices. Page billing
uses the published `page_input` rate. Token billing uses the measured provider
usage and the token rates of the selected offering. Google PDF recognition uses
token billing. An optional `input_page_estimate` states the estimated input
tokens, the source, and the assumptions. It does not include output tokens and
does not set the actual charge.

An offering needs a known billing basis and the related USD rates to serve
recognition. Starport records missing, estimated, or inconsistent usage as an
unknown cost, not as free work. A precheck uses a minimum page charge when one
is available. That precheck does not reserve the cost of a token-billed
request. When a budget applies, the router reserves a bound for the selected
recognition offering, by pages or by tokens, before the recognition call. It
also reserves a bound for the selected chat offering before the chat call. A
refused reservation stops the attempt before dispatch.

Each `extractions` entry of the usage record keeps the offering, the
generation, the call time, the billing basis, the measured tokens, and the
known cost or the failure reason. A recognition charge stays recorded when the
chat call or the stream fails later. A missing whole-request cost does not
remove a known recognition charge. Spend totals include the known charges, but
they cannot prove that all provider work settled.

Each gateway process keeps its own extraction cache, so a document that two
replicas read costs two reads. An expired entry, an evicted entry, or a
dropped fill causes a second read and fails no request.

## Video Jobs

[Video jobs](site/api-compatibility/video-jobs.md) gives the routes, the job
object, polling, the download, and the procedure to
[reconcile an unconfirmed job](site/api-compatibility/video-jobs.md#reconcile-an-unconfirmed-job).
This section gives the storage and billing rules of that surface.

For a model that returns the video in one response, Starport keeps one
provider connection in a bounded worker. Native request identifiers do not
permit provider polling or cancellation, so a cancellation of a native job
returns HTTP 409. A native response receipt keeps the result, the measured
duration, and the asset bytes. Recovery reads this receipt and sends no new
inference request. The first stored receipt is immutable. An exact callback
retry keeps the original timestamp, and a conflicting callback cannot replace
the measured usage or content. Recovery verifies the stored asset bytes before
it tries another download.

A lost response keeps `submission_status` at `unconfirmed` and keeps the
required budget capacity. Starport never repeats uncertain inference
automatically. A timeout, an estimated cost, or a missing asset cannot
establish a charge.

At dispatch, the job record stores an owner deadline:
`STARPORT_JOBS_EXECUTION_TIMEOUT` plus the 30-second bound on the answer write,
from the start of the submit call. After that time, no worker from the dispatch
can record the provider answer. The job API and the reconciliation view show it
as `owner_deadline_at` and `owner_deadline_status` (`not_reached` or `passed`)
while the submission is unconfirmed. Each replica compares the stored time with
its own clock, so keep replica clocks synchronized. A `passed` status does not
close the job or establish a charge. Wait for `passed` before you reconcile a
job, because a worker can record the provider answer until then.

An administrator decision is immutable. Starport stores it in the original job
before it releases budget capacity or the outstanding slot. Job records use
Badger locally and the selected shared KV store in a replicated deployment.
This audit does not depend on the optional SQL audit log. The repository
refuses a change to an accepted decision and refuses to delete its job record.
An exact retry from the same actor returns the accepted decision. Changed
evidence returns HTTP 409. HTTP 503 can follow a committed decision when
settlement fails, so read the decision before you retry. The original
reservation and the catalog valuation stay binding after a restart or a
configuration change.

After a decision, the job ends as `failed` with `native_response_unavailable`.
This value describes the unavailable result. It is not a provider cancellation
and not a free request. Usage records identify `administrator_usage` and
`administrator_no_charge` through `billing_disposition`. Private evidence,
reasons, and provider request identifiers stay on the administrator route.

A later provider response cannot replace the decision or change its charge.
When that response does not confirm the decision, Starport blocks new
admission in the original budget windows, in the same transaction that
publishes the conflict. Other accounts stay available. Starport keeps the
billing evidence and the original private response until the retention
deadline of the response. The billing evidence stays after the asset expires.

### Asset downloads and retention

External video downloads need an explicit origin grant, and the default
denies each one. Set `STARPORT_JOBS_ASSET_DOWNLOAD_ORIGINS` to comma-separated
HTTPS origins with no path, query, or trailing slash, for example
`https://assets.example.com,https://media.example.com:8443`. A provider
response cannot add a grant, and a change needs a restart. A literal loopback
HTTP origin is permitted for local development when you set it explicitly.

The download client sends no inference credential, cookie, or referrer. It
follows no redirect and uses no environment proxy. It always validates the
HTTPS certificate. Each transfer has a 30-second deadline and the asset byte
limit of the submission. `asset_status` reports the retrieval state:

| Value | Meaning |
| --- | --- |
| `pending` | Asset recovery is not complete. |
| `blocked` | The download needs an approved origin. |
| `retry` | A later read or sweep can try the failed transfer again. |
| `invalid` | The content, the size, or changed bytes failed validation. |
| `stored` | Starport holds the asset. |
| `expired` | The retention window ended. For a provider-polled job that stored no asset, the window starts when the job completes, and Starport stops the download attempts. |

Recovery never starts another generation request and cannot extend the
retention window. An asset failure does not discard measured usage or block
budget settlement. Job reads, content reads, cancellation, and reconciliation
stay available after the budget is used up. Routes that start paid work keep
their budget checks.

Each replica permits two concurrent video submission workers by default
(`STARPORT_JOBS_MAX_WORKERS`). The worker limit also bounds concurrent native
asset recovery. A full worker set returns HTTP 503 before provider dispatch.
`STARPORT_JOBS_EXECUTION_TIMEOUT` (default `10m`) bounds native inference,
including the response transfer. A timeout keeps the uncertain work and does
not prove a provider cancellation. Shutdown cancels the workers before the
provider registry and storage close.

Optional usage reports use the submission prices and the measured duration.
Provider cost estimates and terminal states cannot establish a charge. An
explicit measured zero is different from absent usage, and the job record
keeps unknown usage for required settlement.

`STARPORT_JOBS_ASSET_RETENTION` (default `24h`) starts at the stored response
receipt for a native job, and at the first durable asset preparation for a
provider-polled job. A provider-polled job keeps its prepared identity, digest,
measured size, and expiry before it writes the bytes. A lost write
acknowledgment leaves that preparation available for refresh or startup
recovery, and the job reports `asset_status: "pending"` until Starport
verifies the stored bytes. One stored asset has a 256 MiB limit by default
(`STARPORT_JOBS_MAX_ASSET_BYTES`).

Video receipts and assets use immutable publication in `retained-v1`, the
same as file bytes. Expiry confirms the backend retirement before it marks the
cleanup complete, and a late writer cannot create the retired content again.
Backups must keep the retirement markers. Job schema 5 needs a coordinated
migration. On a versioned object store, noncurrent payload versions and
incomplete uploads need backend cleanup. Keep the current retirement markers
when you configure that cleanup. The gateway retention window does not set a
physical deletion deadline for backups or object versions.

Video bytes go to the backend that [File Storage](#file-storage) configures.
With `STARPORT_FILES_BACKEND=objectstore`, each node serves a video. With the
filesystem default, only the node that stored a video serves it.

### Provider polling and the outstanding limit

A local timeout does not prove that provider work stopped. The outstanding
slot stays held until the provider confirms a terminal state, and a timeout
does not prove a zero charge or permit a reservation refund. **Check provider**
on the Jobs page, or the `reconcile` route, uses the current caller
authorization to check the existing provider handle. A provider error keeps the
job and its capacity claim. An unconfirmed submission has no trusted provider
handle, so it refuses this action. The sweep reports `awaiting_reconciliation`
for accepted jobs after the polling window. That count describes the records
of that pass, not new failures.

`outstanding_jobs` on the account limits or on a gateway API key sets the
limit, and the lower value applies. The default is eight. An account at its
limit gets HTTP 429 with `rate_limit_error`. The limit is a level, not a rate:
a submission increases it, a terminal state decreases it, and no interval
resets it. It bounds concurrent provider work, so it adds to the request and
token rate limits and does not replace them.

### Correct an administrator billing decision

Use a correction when new evidence changes an accepted decision. The
[reconciliation routes](site/api-compatibility/video-jobs.md#reconcile-an-unconfirmed-job)
include the two correction routes. A correction never submits another
generation. It uses the pinned prices. For a job with a budget reservation, it
also uses the original reservation and its budget windows. The first decision
and independent provider evidence stay immutable.

A new correction must fall within a 90-day period. For a job with a budget
reservation, the period starts when the reservation first settles, and the
reservation store checks it with its own clock when the correction commits. A
reservation that has not settled has no deadline yet. For a job without a
reservation, the period starts at the first administrator decision, and the
check uses the time of the correction request. A correction never extends
this period. An exact accepted retry
stays idempotent after the period ends. Unresolved reservations and accepted
audit evidence do not expire through retention cleanup.

1. Read the reconciliation inspection route.
2. Review the first decision, the late provider evidence, the latest
   correction, and the pinned valuation.
3. Copy `correction_binding` into the `binding` of the new request.
4. Supply a new stable `decision_id`, the actual quantities or explicit
   no-charge evidence, an evidence reference, and a reason.
5. Submit the request to the corrections route.
6. After an unavailable response, read the result before you retry.

An empty `correction_binding` with `correction_unavailable_reason` means that
required settlement cannot support the inspection now. Starport keeps the
intent before it changes a charge. It then commits the job, the audit outcome,
the required charge, and the dispute resolution in one transaction. A pending
intent does not change the effective billing. A new intent can replace a
pending intent and keeps both. It cannot erase an applied decision. An older
exact retry never reverses a newer correction.

Optional reports retry in the order of the applied decisions. A report failure
does not stop a new required budget decision. Activity and exports keep the
original billing fields with the corrected values, and a correction adds no
request count. Report outcomes are `delivered`, `expired`, or `disabled`. When
the original report expires before delivery, the inspection records
`reporting_expired_at` and keeps `accounted` at false. Required audit history
stays in the selected KV store after optional usage expires, and a missing
audit record stops further correction. Job payload schema 6 and correction
history schema 1 need the matching migration.

## Guardrails

[Guardrails](site/api-compatibility/errors-and-limits.md#guardrails) gives the
checks, the settings, the refusal, and a procedure. The `pii` check finds card
numbers that pass the Luhn check and US social security numbers in the dashed
form. It makes no model call. A configured check that cannot evaluate the text
refuses the text. An unknown check name, or the `moderation` check with no
model, stops startup. A deployment with no configured check adds no work to
the request path.

## Semantic Cache

[Semantic cache](site/storage/caches.md#semantic-cache) gives the settings, the
request header, and the response headers. The layer stores no response of its
own. It keeps vectors that point at exact cache entries, and it drops a vector
when its entry expires. A match stays inside one similarity scope: the
account, the catalog generation, the model, the sampling parameters, the tools,
and the routing policy. Only the prompt text can differ. A failure of the
embedding call or of the index does not block the request.

## Preset Revisions

[Revisions](site/api-compatibility/routing-and-presets.md#revisions) gives the
selection syntax, the history and rollback routes, and the concurrency check.
Each preset save is an immutable revision, and the revision number is also the
concurrency token of an update. A deleted preset loses its history.

## Container Start

The default Compose file starts one Starport process with Badger, SQLite, and
local file storage. Its optional `.env` file passes the provider values that
the catalog declares into the container. This example uses OpenAI:

```bash
cp .env.example .env
chmod 600 .env
# Edit .env. Set STARPORT_SECURITY_MASTER_KEY and OPENAI_API_KEY.
docker compose build starport
docker compose run --rm starport auth bootstrap --name "<key-name>"
docker compose run --rm starport auth rotate
docker compose up -d starport
```

Save the gateway API key that the bootstrap prints. Do not bootstrap the same
identity repository again. The rotation prepares the local admin token for the
network bind of the container. Keep its printed value private.

The host publishes the API on `127.0.0.1:7827`. Set `STARPORT_PORT` to change
the host port. Add an authenticated TLS ingress before you expose the service
to a remote network. The container binds `0.0.0.0` inside its own network
namespace.

The image selects four explicit roots. These defaults apply when an operator
supplies no path override:

| Volume | Container path | State |
| --- | --- | --- |
| `starport-config` | `/var/lib/starport/config` | Primary configuration at `starport/config.env`. |
| `starport-data` | `/var/lib/starport/data` | Badger at `badger/`, SQLite at `sqlite/starport.db`, file bytes at `files/`, the local admin token, and the catalog baseline at `catalog/baseline/`. |
| `starport-state` | `/var/lib/starport/state` | The catalog runtime at `catalog/runtime/default/` and the credential state. |
| tmpfs | `/var/lib/starport/cache` | Cache data that Starport can make again. A restart clears it. |

The container has a read-only root file system, and `/tmp` uses tmpfs. A
deployment that writes outside the declared mounts stops at start. Move a path
override inside one of the three volumes. Run
`docker compose run --rm starport config paths --json` to see the selected
paths. Badger uses synchronous writes in this recipe. Back up the three named
volumes and the master key. A container replacement keeps the volumes, and
`docker compose down --volumes` deletes them.

This recipe needs fresh storage. Earlier Compose versions used Valkey for KV
records and different local path defaults, and a change of the storage mode
does not migrate those records. Keep the earlier configuration and volumes
until you verify a migration.
[Storage migration](site/storage/migration.md) gives the moves of this release.

Do not scale the local recipe to more than one process. The
[fleet recipe](FLEET_INITIALIZATION.md#container-recipe) needs shared Valkey,
PostgreSQL, and object storage.
[Deployment recipes](site/architecture/recipes.md) compares the recipes, and
[production status](PRODUCTION-STATUS.md) gives the recovery limits that
remain.

## Limits and Shutdown

[Request limits](site/api-compatibility/errors-and-limits.md#request-limits)
gives the HTTP limits and the HTTP 413 answer, and
[Graceful shutdown](site/operate-starport/upgrades.md#graceful-shutdown) gives
the shutdown order.

`STARPORT_SERVER_MAX_REQUEST_SIZE` defaults to 33554432 bytes (32 MiB). A
caller attaches an image, an audio file, or a document as base64 in the JSON
body, and base64 makes a payload larger by one third. Thus the default holds
one file of about 25 MB, which is the largest single file that provider APIs
frequently accept. Increase the limit if your callers send larger files. The
gateway holds the body in memory while it reads it.

## Metrics, Traces, and Usage Export

[Observability](site/operate-starport/observability.md) gives the
[metrics](site/operate-starport/observability.md#metrics), the
[traces](site/operate-starport/observability.md#traces), and the
[usage export](site/operate-starport/observability.md#usage-export). Point a
Prometheus scrape job at the gateway:

```yaml
scrape_configs:
  - job_name: starport
    static_configs:
      - targets: ["<gateway-host>:<port>"]
```

For `STARPORT_TELEMETRY_METRICS=admin`, add a gateway API key with the `admin`
scope as a bearer credential:

```yaml
    authorization:
      type: Bearer
      credentials: "<admin-gateway-api-key>"
```

A budget refusal writes no usage record, so
`starport_budget_refusals_total` counts the refusals of the preflight budget
check. It does not count a refusal of the router reservation for a selected
attempt. The request span holds `starport.overhead_ms` and `starport.ttft_ms`.
Span attributes and metric labels never hold an account, a key, or prompt
content.

The usage sink also writes its buffer at shutdown. A drop leaves a gap only in
the streamed copy. Each export row holds the cache fields (`cache_status`,
`cache_semantic`, `cache_similarity`) and the guardrail fields
(`guardrail_verdict`, `guardrail_check`) after the cost columns. The
`guardrail` filter accepts `refuse` or `redact`.

## Audit Log

[Audit log](site/operate-starport/observability.md#audit-log) gives the
record, the routes, and the retention setting, and
[The audit chain across an upgrade](site/operate-starport/upgrades.md#the-audit-chain-across-an-upgrade)
gives the upgrade procedure. The log covers gateway API keys, accounts, account
templates, teams, memberships, grants, shared credentials, BYOK credentials,
presets, and the authentication mode.

Each record names its actor with one prefixed string:

- `key:<name>` is a gateway API key, by name when it has one and by ID
  if not.
- `console:<grant>` is a machine-local console session: `ticket` or
  `local-token`.
- `user:<subject>` is an identity-grant console session.
- `anonymous` is a caller with no authenticated identity.

The outcome is `ok` when the store accepted the change and `error` when the
store refused it. A request that fails before the store, such as a validation
failure, records nothing. A write with no request context has an empty
`request_id`. A failed audit write goes to the process log and does not change
the response, because the change already occurred.

`source_ip` is the TCP peer address of the request. The gateway does not read
`X-Forwarded-For` or `X-Real-IP`, because a client can set them. Behind a
reverse proxy or a load balancer, `source_ip` is the address of the proxy. Use
the access log of the proxy, joined by time and `request_id`, to find the
client. The gateway stores at most 512 bytes of the User-Agent.

The listing accepts the `action`, `actor`, `since`, `until`, `limit`, and
`cursor` filters:

```bash
curl --fail-with-body \
  -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
  "$STARPORT_URL/api/v1/admin/audit?action=key.create&limit=50"
```

### Tamper-evident chain

The `hash` of a record is the hex SHA-256 of a versioned, length-prefixed
encoding of the tag `starport.audit.v1`, `seq`, `prev_hash`, the time, the
actor, the action, the subject, the outcome, the `request_id`, `source_ip`, and
`user_agent`. `chain_version` names the encoding, and it is `1`. All replicas
append to one chain. Each append locks one head row in the same transaction as
the insert, on SQLite, PostgreSQL, and MySQL. A verification finds these
changes that a person makes directly in the database:

- A changed field in a record.
- A deleted record, also the newest one.
- Two records that changed position.
- A record that has no chain position.

A database owner can write each record and each hash again, and the result
verifies. Send the hashes off the host, so that a rewrite does not agree with a
copy that the database owner cannot change.

`starport audit verify` and `starport audit verify --json` run no migration and
write nothing, so they are safe beside a running gateway. The command exits
with code 0 when the chain verifies. When the chain is broken, it prints the
first broken `seq` and the reason, and exits with code 1. The route gives the
same check:

```bash
curl --fail-with-body -o audit-verify.json \
  -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
  "$STARPORT_URL/api/v1/admin/audit/verify" &&
  jq -e '.ok == true' audit-verify.json
```

```json
{"ok": false, "checked": 19, "first_seq": 12, "last_seq": 30, "broken_seq": 30, "reason": "hash does not match the record content", "anchor": {"seq": 11, "hash": "…", "row_count": 11, "reason": "prune", "recorded_at": "2026-11-30T09:00:00Z"}}
```

The route answers `200` for a broken chain too, so `jq -e` checks `ok`. For a
broken chain, `jq` prints `false` and exits with status 1. The walk stops at
the first break, so `checked` and `last_seq` include the broken record.

### Retention and anchors

After an audit write, each gateway prunes at most one time each hour. A prune
removes only the oldest records, as one run of `seq` values that starts at the
oldest record. In the same transaction, it writes an anchor with the `seq` and
the hash of the last record that it removed. Verification starts after the
newest anchor. Thus a record older than the window stays until each record
before it is also older than the window.

### Export the log

`GET /api/v1/admin/audit/export` streams the chained records as NDJSON, oldest
first. `from` (inclusive) and `to` (exclusive) accept RFC 3339 times. The
export holds each record from the first `seq` in the window to the last one.
Record times can be out of `seq` order, so a record from outside the window can
appear between them:

```bash
curl --fail-with-body \
  -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
  "$STARPORT_URL/api/v1/admin/audit/export?from=2026-11-01T00:00:00Z" \
  -o audit.ndjson
```

An export is one run of the chain, so it verifies without the gateway. The
`prev_hash` of the first record starts the walk. Each next record must link to
the record before it and calculate to its `hash`.

### Send the hashes off the host

With a webhook receiver, the gateway sends one `audit.recorded` event for each
record after its transaction commits. Store these events where the database
owner cannot write. To find a rewrite, compare the stored hashes with an export
or a verification. A receiver finds a dropped event as a gap in `seq` and gets
the record from the export route.

### Upgrade to the chain

Migration `0014_audit_chain` adds the chain columns and tables. Records that
existed before it keep their fields and get `seq` 0. At the first start after
the migration, the gateway chains them one time, in their original order, and
then records an `adopt` anchor with their count. After that, a record with
`seq` 0 is a verification failure. Upgrade all replicas together. A replica
that runs an older binary writes records with no chain position and prunes
with no anchor, and both show as a broken chain.

## Webhooks

[Webhooks](site/operate-starport/observability.md#webhooks) gives the
settings, the event types, the envelope, the signature header, and the
delivery limits. The gateway sends these events:

- `budget.exhausted` when a budget refusal writes a 402 answer.
- `job.completed`, `job.failed`, and `job.cancelled` when an asynchronous job
  gets to its terminal state, one time for each job.
- `provider.health.changed` when the status page of a provider changes to a
  new indicator.
- `key.created` and `key.deleted` when an admin change occurs.
- `audit.recorded` when an audit record commits, with its chain hashes.

Use this example to test a signature check. With the secret
`whsec_demo_secret` and this body:

```json
{"id":"evt-sample","type":"budget.exhausted","time":"2026-08-30T00:00:00Z","data":{"scope":"account"}}
```

the header value is
`sha256=45f5f4544c3390994afa396a4fe0415d0c9574a32a3e1973bd9342b3e02a5b1d`.
Calculate the same HMAC over the received bytes, and compare the values with a
constant-time comparison.

At shutdown, the dispatcher delivers the events that are already in the queue
before it stops. Read the webhook state with no scrape:

```bash
curl --fail-with-body \
  -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
  "$STARPORT_URL/api/v1/admin/webhooks"
```

The answer names each receiver with its credential and query string removed.
It also gives the event types, the queue depth and capacity, and the dead
letter count since the process started. A deployment with no receiver answers
`"configured": false` with an empty endpoint list and the same event list. The
console Settings page reads this route.

## Failure Diagnosis

Run `starport doctor --probe` before you start the server. The output names
each failed check and redacts all secret values.

- `provider credential master key is required`: set
  `STARPORT_SECURITY_MASTER_KEY`. On an empty local root, `starport dev` or
  `starport serve` creates the master key. Refer to
  [Initialize Persistent State](#initialize-persistent-state).
- `starport setup state is incomplete`: inspect the named configuration file,
  and then run the named recovery command.
- `a gateway API key is required; run "starport auth bootstrap --name <name>"`:
  create the first named identity in the configured storage. On an empty local
  root, `starport dev` or `starport serve` creates it.
- The provider credential state is `not_configured`: set one of the
  conventional, derived, cloud, or secret-reference values that the Starmap
  profile of the provider declares.
- HTTP 401: the bearer value does not match an active stored identity.
- HTTP 403: the identity does not have the necessary scope, or it owns a
  different key.
- No route: the model, the provider policy, the account policy, a capability,
  the context limit, or the current offering availability refused each route.
- An SDK check that reports `UNVERIFIED`: install the named optional official
  SDK before you count that client as tested.

Starport writes structured JSON logs to standard error by default. Each request
log holds a request ID. Do not log raw gateway API keys, provider credentials,
or master keys. For client-IP logs, Starport trusts only the direct TCP peer.
It ignores `X-Forwarded-For` and `X-Real-IP`.

## Release Gate

Run these checks before you promote a production image:

```bash
bash scripts/verify-v1-architecture.sh
go test ./...
go test -race ./internal/inference ./internal/catalog ./internal/routing ./internal/execution ./internal/availability ./internal/response/cache ./internal/app ./internal/server
go vet ./...
make lint
make build
docker build .
bash scripts/smoke-openrouter-sdks.sh
```

The verifier must exit 0 and report `Summary: 11 passed, 0 failed`. The
required raw HTTP smoke checks must pass. An optional SDK check can pass or
report `UNVERIFIED`. Do not report an SDK that was not tested as compatible.
