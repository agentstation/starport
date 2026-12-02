# Starport v1 Operator Guide

Last updated: 2026-08-11

This guide covers a single Starport process and a Valkey-backed multi-node
deployment. Starport starts when storage, Starmap, and the initial gateway
identity are usable. Provider credential state does not control gateway
readiness.

The security review answers live in the
[security posture document](SECURITY-POSTURE.md).

## Requirements

- Go 1.27.4 for a source build.
- A writable Badger path, or a reachable Valkey service.

Local initialization generates the credential-encryption master key. A
production deployment must supply a master key with at least 32 bytes through
its environment or secret manager. Do not reuse that value as a gateway API
key. Starport stores only the SHA-256 hash of each gateway key.

## Local Development

Set any conventional provider credentials that you want Starport to discover.
Then start a persistent development gateway:

```bash
export OPENAI_API_KEY="replace-with-provider-inference-key"
starport dev
```

The command binds to `127.0.0.1` on port 7827. It reads `config.env` and the
process environment through the same loader as `starport serve`. It forces
loopback, standard output logs, and plain HTTP. On an empty local root, the
first run initializes the root. See
[Initialize Persistent State](#initialize-persistent-state). The first run
prints the new gateway API key once, then the banner, and opens the console in
a browser:

```text
Initialized Starport.
Configuration: /Users/<user>/Library/Application Support/starport/config/config.env
Data: /Users/<user>/Library/Application Support/starport/data
Gateway API key (shown once): replace-with-generated-gateway-key
Starport development gateway
URL: http://127.0.0.1:7827
Authentication: required
Console (one-time launch link): http://127.0.0.1:7827/launch?lt=replace-with-ticket
```

A later run reads the same root and prints only the banner. The key from the
first run still works. `starport dev` and `starport serve` share one root and
one key set.

When another process holds port 7827, `dev` tries other ports in this order:

1. Port 7373.
2. Port 7678.
3. Twenty random ports from 7000 through 7999.
4. Any free port.

It prints `Port 7827 is busy. Bound port 7373.` before
the `URL:` line. A port from `STARPORT_SERVER_PORT` or the configuration file
turns off the fallback. `starport ui` and `starport auth url` read the bound
port from `gateway-endpoint.json` in the state directory.

Add `--no-open` to print the link without opening a browser. Add `--no-auth`
to serve without a gateway API key. The banner then reports
`Authentication: disabled` and prints no key.

Persistent development refuses a configuration that it cannot own. It refuses
shared or external management. It also refuses KV, SQL, file, and cache
settings that move storage away from the platform roots. The error names each
setting and offers `starport serve` or `starport dev --ephemeral`.

Keep the development process open. In a second terminal, set the printed key
and check the gateway:

```bash
export STARPORT_API_KEY="replace-with-generated-gateway-key"
curl --fail http://127.0.0.1:7827/health/ready
curl --fail-with-body \
  -H "Authorization: Bearer $STARPORT_API_KEY" \
  http://127.0.0.1:7827/api/v1/models
```

The model response contains the active Starmap catalog view. It does not prove
that a provider accepts its resolved credential. The first inference attempt
provides that evidence.

`starport dev --ephemeral` starts a scratch gateway. It uses in-memory
storage, creates no configuration file, and keeps its catalog state in a
scratch directory that it removes on exit. It prints a new gateway API key on
each run. See [Development scratch recovery](#development-scratch-recovery).

## Deployment recovery

Use [Coordinated deployment recovery](RECOVERY.md) for stopped deployment backups, activation, and exact retries.
Keep all writers fenced through fresh gateway readiness. No production test qualifies deployment recovery yet.

## Development scratch recovery

`starport dev --ephemeral` keeps Badger and SQLite in memory. Its catalog state and uploaded files use a private `starport-dev-` directory under the operating system temporary directory.
The directory contains `files/`, `catalog/`, and `cache/`.
After application construction succeeds, the private `.starport-development/session.json` record binds these directories to their native filesystem identities.
The session holds `.starport-development/session.lock` until its resources close.

Normal shutdown removes verified scratch state. A later development run can remove abandoned state after the prior process exits.
Recovery requires a valid ownership record and an exclusive lock. It preserves live sessions, changed identities, unknown files, and unrecognized records.
Cleanup never selects a directory from its name or process identifier alone.

A recovery warning names preserved directories. Inspect those paths before manual recovery and confirm that no development process uses them.
Failed or interrupted initialization without a complete ownership record requires manual recovery.
Each startup scans at most 16,384 temporary entries and examines at most 256 candidate sessions. A limited scan reports `scan_limited`.

## Authentication Mode

Starport requires a gateway API key on every inference and management route by
default. An operator can turn that requirement off for a deployment where it
buys nothing: a workstation, a private container, a test rig.

Four places can state the mode. The first that states it wins:

| Source | How | Survives a restart |
| --- | --- | --- |
| `flag` | `--no-auth` on `starport serve` or `starport dev` | no |
| `config` | `STARPORT_SECURITY_AUTH_MODE=disabled` | yes |
| `console` | the switch under Settings | yes |
| `default` | nothing stated | `required` |

A flag or a configuration value fixes the mode for the process. The console
switch is refused while either is set, and the refusal names the value to
change, so an operator is never told only that they may not.

```bash
curl --fail-with-body http://127.0.0.1:7827/api/v1/auth/mode
```

That route needs no credential in either mode. It reports the mode, which of
the four sources stated it, whether this caller may change it, and why not
when they may not.

### The exposure tripwire

Starport refuses to start with authentication disabled on an address the
network can reach. Loopback is exempt: a caller who is already on the machine
gains nothing from a key. To run open on a reachable address, state it:

```bash
starport serve --no-auth --allow-remote-no-auth
```

A stored `disabled` mode is re-checked against the address this process binds.
A data directory carried from a laptop to a public address does not carry an
open gateway with it — the gateway falls back to `required` and warns, naming
the bind host.

The console switch enforces the same rule from the other side: it can be used
only from the machine running the gateway. An open gateway can always be closed
from that machine, and cannot be opened further from anywhere else.

### The local admin token

Issuing a gateway API key is itself an admin act, so a freshly installed
gateway would have no first move. Starport breaks that circle with a token the
machine gives itself. It is not a gateway API key:

| | Gateway API key | Local admin token |
| --- | --- | --- |
| Belongs to | an account | nobody |
| Proves | who you are | that you are on this machine |
| Lives in | a SHA-256 lookup hash in its key record | one file, mode 0600 |
| Prefix | `STARPORT_` | `starport_local_` |
| Issued by | an admin act | the machine, on first start |
| Revoked by | deleting the key | rotating the file |

```bash
starport auth status   # generation, age, and the exposure answer
starport auth token    # print this machine's token
starport auth url      # a one-time console launch link
starport ui            # mint that link and open it
```

`starport ui` reads the token file rather than calling the gateway, so it
produces a launch link whether the gateway is up, down, wedged, or refusing
the operator. That is the case an operator reaches for it in.

### Opening the console

A console session is one thing: a signed, HttpOnly cookie the gateway issues
and the browser cannot read. What differs is the grant that mints it. Three are
registered, and the console session route accepts them by name:

| Grant | Presents | Answers | Ships |
| --- | --- | --- | --- |
| `ticket` | a one-time launch ticket in the URL | where you are | yes |
| `local-token` | the local admin token, pasted | where you are | yes |
| `identity` | an identity provider assertion | who you are | inert until configured |

The first two are machine-local by construction. A launch ticket is minted from
the token file by `starport ui` or printed at start, and the paste path compares
the same token in constant time. Neither names a person, which is why neither
borrows the vocabulary of identity. A browser that reaches the console with no
session lands on a first-contact page that states whether the address it was
served on is loopback, takes the token, and prints the two commands that avoid
the paste:

```bash
starport auth token --copy   # the token, on this machine's clipboard
starport auth url --open     # a launch link, opened here
```

The third grant ships inert: with nothing configured it refuses every request
with `ErrIdentityProviderNotConfigured`, and the routes answer that this
deployment configured no identity provider. An operator fills the slot with
the `STARPORT_IDENTITY_OAUTH_*` settings below. It is also the only grant
allowed to describe itself in the vocabulary of identity; no machine-local
surface uses those words, and `scripts/verify-console-session-grants.sh`
enforces that.

For a deployment where the operator is not at the machine, the console takes a
gateway API key instead. That is a different credential with different
consequences: it authenticates a caller and is metered against an account, where
the token above is the operator of the machine.

### Identity providers

An enterprise deployment lets people authenticate through an identity
provider the operator registers with that provider. There are three
acquisition paths — per-provider OAuth applications, enterprise SSO
through WorkOS, and a generic OpenID Connect issuer (see
[OpenID Connect](#openid-connect)) — and any of them may be configured:

```bash
# Where a provider sends the browser back, shared by every path. Defaults
# to the gateway's own bind address, which is right for local use; a
# deployment behind a proxy or a domain sets the address the browser
# actually reaches.
STARPORT_IDENTITY_CALLBACK_BASE_URL=https://gateway.example.com

# OAuth applications, one per provider.
STARPORT_IDENTITY_OAUTH_GOOGLE_CLIENT_ID=…
STARPORT_IDENTITY_OAUTH_GOOGLE_CLIENT_SECRET=…

STARPORT_IDENTITY_OAUTH_GITHUB_CLIENT_ID=…
STARPORT_IDENTITY_OAUTH_GITHUB_CLIENT_SECRET=…

# Enterprise SSO through WorkOS. The key and client come from the WorkOS
# dashboard; the organization (or a connection) names which enterprise
# directory people arrive from, and at least one of the two is required.
STARPORT_IDENTITY_WORKOS_API_KEY=…
STARPORT_IDENTITY_WORKOS_CLIENT_ID=…
STARPORT_IDENTITY_WORKOS_ORGANIZATION=org_…
#STARPORT_IDENTITY_WORKOS_CONNECTION=conn_…
```

Register the callback address with the provider as
`<base>/console/identity/<provider>/callback` — for WorkOS, add
`<base>/console/identity/workos/callback` as a redirect URI in its
dashboard. A configured provider appears
on the first-contact page as a choice; choosing it runs the provider's
consent flow and comes back with the same session cookie every other grant
mints, recording the provider-issued subject it was minted for. The person's
record — subject, email, display name — is upserted in the identity store on
each pass, so a returning person is the same user.

The identity records live in the relational store — the embedded SQLite by
default, or the configured Postgres or MySQL. A half-configured path (an ID
without its secret, a WorkOS key without its client, or WorkOS with no
organization or connection) is refused at start rather than silently
skipped. A WorkOS arrival resolves to the same user shape an OAuth arrival
does; the paths differ only in who vouches.

The identity routes stay mounted on every deployment.
`GET /console/identity/providers` answers with the configured list — empty
when there is none — and the other identity routes answer 503 naming these
settings, so a reader learns the deployment has no identity provider rather
than guessing at an absent feature.

### OpenID Connect

Starport can use any OpenID Connect issuer as an identity provider. Okta,
Microsoft Entra ID, and Keycloak are examples. Starport uses the
authorization code flow with PKCE, a state value, and a nonce. It verifies
the signature of each ID token against the issuer's published keys (JWKS).
It also verifies the issuer, the audience, the expiry, and the nonce.

Register Starport as a web application client at the issuer. Use this
redirect URI:

```text
<base>/console/identity/oidc/callback
```

Then set these settings:

```bash
# The issuer URL. It must be the same as the "issuer" value in the
# issuer's discovery document. Use https. Plain http is permitted only
# for a loopback host, for local tests.
STARPORT_IDENTITY_OIDC_ISSUER_URL=https://idp.example.com/oauth2/default

STARPORT_IDENTITY_OIDC_CLIENT_ID=…

# Set the client secret directly, or as a secret reference. Do not set
# both.
STARPORT_IDENTITY_OIDC_CLIENT_SECRET=…
#STARPORT_IDENTITY_OIDC_CLIENT_SECRET_REFERENCE=env:OIDC_CLIENT_SECRET

# Optional. Starport always requests openid, email, and profile. Add the
# scopes that your issuer needs to put groups in the ID token.
#STARPORT_IDENTITY_OIDC_EXTRA_SCOPES=groups

# Optional. The ID token claim that holds the groups. The default is
# "groups".
#STARPORT_IDENTITY_OIDC_GROUPS_CLAIM=groups

# Optional. The name the console shows for this provider. The default is
# "OpenID Connect".
#STARPORT_IDENTITY_OIDC_DISPLAY_NAME=Company SSO
```

The issuer URL has a different shape for each issuer type. These are
examples. For the correct value, copy the `issuer` value from the discovery
document at `<issuer>/.well-known/openid-configuration`.

| Issuer type | Example issuer URL |
| --- | --- |
| Okta style | `https://idp.example.com/oauth2/default` |
| Entra ID style | `https://<issuer-host>/<tenant-id>/v2.0` |
| Keycloak style | `https://idp.example.com/realms/<realm>` |

The client secret reference uses the same grammar as a provider credential
reference, for example `env:NAME`, `file:/path`, or a secret manager
reference. Refer to
[secret references](site/configure/secret-references.md). Starport reads
the reference one time, when the provider first becomes ready. Starport
keeps the value in memory. After you rotate the secret, restart the
gateway.

Starport discovers the issuer at startup in the background, with a 10 second
limit. If discovery fails, the gateway starts without the provider. The log
shows a warning, and a request to the provider fails until discovery
succeeds. Starport tries discovery again on a request, at most once every
30 seconds.

Starport records the subject as `oidc:<sub>`. It records the `email` claim
only when the `email_verified` claim is the boolean `true`. Otherwise the
user has no email. It reads the
groups from the configured claim. The claim can be an array of strings or
one string. The groups go to the role mapping in
[Identity roles](#identity-roles).

Each issuer type puts groups in the ID token in a different way:

- Okta style: add a groups claim to the authorization server, and request
  the scope that the claim needs.
- Entra ID style: set the groups claim in the token configuration of the
  application registration. The claim holds group object IDs, not names.
  Use the IDs in the role settings.
- Keycloak style: add a group membership mapper to the client, with the
  token claim name `groups`. Turn off the full group path if the role
  settings use plain names.

### Identity roles

Each identity user has one role. The role sets the scopes of the user's
console session:

| Role | Scopes | Admin plane |
| --- | --- | --- |
| `member` (default) | The account scopes | None |
| `auditor` | The account scopes and `admin:read` | Reads the admin pages and routes. Changes nothing. |
| `admin` | The account scopes and `admin` | Reads and changes the admin plane. |

The `auditor` role does not read the shared provider credentials. The
routes under `/api/v1/providers/{provider}/credentials` need `admin`.

To give a role from the identity provider, set these settings. Each one is
a comma-separated list:

```bash
STARPORT_IDENTITY_ROLES_ADMIN_GROUPS=gateway-admins
STARPORT_IDENTITY_ROLES_ADMIN_EMAILS=ada@example.com
STARPORT_IDENTITY_ROLES_AUDITOR_GROUPS=security-review
STARPORT_IDENTITY_ROLES_AUDITOR_EMAILS=grace@example.com,alan@example.com
```

- A group matches exactly as the provider spells it. WorkOS and OpenID
  Connect supply groups. For OpenID Connect, the groups come from the
  configured groups claim.
- An email matches without case, and only when the provider verified the
  address. Google and GitHub supply a verified email. An OpenID Connect
  email counts only when `email_verified` is `true`. Starport ignores an
  unverified email.
- A user who matches more than one rule gets the highest role.
- A user who matches no rule is a `member`.

Starport applies the mapping each time the user authenticates through the
identity provider. A role that the mapping set belongs to the mapping. When
the user no longer matches, the next authentication returns the user to
`member`. The console shows a mapped role, but it cannot change it. Change
the settings instead.

An admin can set the role of an unmapped user on the console Members page,
or with `PUT /api/v1/admin/users/{user_id}/role` and the body
`{"role": "auditor"}`. A role that an admin set stays until an admin
changes it or a mapping rule matches the user. An open session gets the
new role on its next request.

The audit log records each role change. The action is `user_role.update`
for a change from the console or the admin route, and `user_role.map` for a
change that the mapping made. `GET /api/v1/auth/access` returns the admin
access of the caller as `none`, `read`, or `write`.

The role field is in the user record. A user record from before roles
existed reads as `member`, so an upgrade needs no migration.

### Identity account selection

An identity session can use only accounts granted to its user or teams.
Starport selects the account automatically when the grants name exactly one distinct account.
When the grants name several accounts, send `X-Starport-Account-ID` with each API request.
Starport returns `409 account_selection_required` when the request supplies no selection.
An ungranted account returns 403. No grant permits access to the deployment's default account implicitly.

For cross-origin clients, set `STARPORT_SECURITY_ENABLE_CORS=true` and name the console origin in `STARPORT_SECURITY_ALLOWED_ORIGINS`.
When CORS is active, the server permits the account selection header.
Session credentials require an explicit origin. The wildcard origin does not permit session credentials.

Identity sessions receive account scopes. The [identity role](#identity-roles) of the user decides any admin access.
Removing a user, grant, or team membership invalidates affected authorization.
Each queued batch line checks current policy before execution. Its account and caller identity remain fixed.

Before each batch line runs, Starport atomically records its input digest and request identity against the current batch state.
Cancellation through another replica prevents later line claims. Lines claimed before cancellation can finish.
A failed or ambiguous claim acknowledgment permits no dispatch. Reading a retained claim does not permit another execution.
Each claimed line receives a stable output file before dispatch. Starport records the result digest and writes its bytes before starting another line in that worker slot.
A process restart preserves completed line files. If result storage fails, Starport stops further dispatch and retains the outstanding batch claim.
The record reports `batch_result_storage_unavailable`. It does not repeat the provider call.

Prepared line files retain their original expiry. Internal checkpoints do not appear in ordinary file listings.
The storage bound counts checkpoints and aggregate files while both exist. File scans continue beyond the first page.
The worker and background sweep reconstruct complete aggregates from retained line results without another provider request.
Each aggregate keeps one stable identity, content digest, and original expiry across retries.
Starport confirms the aggregate bytes and batch references before it retires line checkpoints.
A batch status request reads the record without reconstructing its files.

Peak storage includes line checkpoints and aggregates until cleanup completes. A quota refusal preserves retained results.
Free legitimate capacity before retrying recovery. Do not widen the original batch bound through replacement configuration.
Incomplete failed runs retain their claims.

After restart, the background sweep resumes only lines that durable records prove never started.
It validates current caller permission before claiming another line. Each resumed line also requires normal authorization and budget admission.
Completed results remain available. Uncertain claims never permit automatic replay.

Batch records retain a gateway API key hash or an account-scoped, batch-scoped console receipt.
They do not retain bearer secrets or reusable console cookies.
Expired receipts, signing-key changes, and withdrawn permission prevent new claims.
Affected untouched lines remain pending until recovery can validate permission.

Shutdown refuses new batches and stops later line dispatch. Admitted calls retain time to finish and store their results.
Starport waits for batch cleanup before closing its dependencies.

If the shutdown deadline expires, Close returns an error and leaves those dependencies open.
A later Close call can finish after workers drain. Forced process termination still requires recovery from durable evidence.
Untouched lines and uncertain claims never gain permission to run from shutdown alone.

File cleanup now confirms permanent retirement before it releases metadata or quota.
A delayed writer cannot replace a retired identity. Full batch recovery qualification remains open.

The console account picker remains incomplete in this candidate.
API clients must supply the selection header when the grants name multiple accounts.

### Directory provisioning (SCIM)

An identity directory such as Okta or Microsoft Entra ID can add, change,
and deactivate people and teams through SCIM 2.0. SCIM needs a configured
[identity provider](#identity-providers). Without one, every SCIM route
returns 503 after the token check.

The SCIM base URL is the identity callback base URL with `/scim/v2` added:

```text
https://gateway.example.com/scim/v2
```

The directory sends one SCIM token. To issue it, open Settings, go to
Directory provisioning, and select Create token. An admin can also send
`POST /api/v1/admin/scim/token`. The response shows the secret one time.
Starport keeps only a hash. To rotate the token, select Rotate token or send
the same request again. Rotation issues a new token and removes the old
tokens at once, so put the new token in the directory immediately.
`GET /api/v1/admin/scim` shows the base URL and when the current token was
issued. It never shows a secret.

The SCIM token reaches only `/scim/v2`. It does not reach `/v1`, `/api/v1`,
or the admin plane. No other key or console session reaches `/scim/v2`, and
`STARPORT_SECURITY_AUTH_MODE=disabled` does not open it. A key with the
`scim` scope comes only from the routes above. The key routes refuse the
`scim` scope.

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

Microsoft Entra ID values, in the enterprise application. On the
Provisioning tab, select New configuration. An older page asks for
Provisioning Mode, and the value is Automatic. Then, under Admin
Credentials:

| Entra setting | Value |
| --- | --- |
| Tenant URL | The SCIM base URL |
| Secret Token | The SCIM token |

Select Test Connection before you save.

Keep the default Entra attribute mappings. `userName` takes the user
principal name. Starport reads `emails[type eq "work"].value` and the
`active` switch that Entra sends.

The SCIM surface supports:

- `GET`, `POST`, `PUT`, `PATCH`, and `DELETE` on `/Users` and `/Groups`.
- The filters `userName eq "…"` and `externalId eq "…"` on users, and
  `displayName eq "…"` and `externalId eq "…"` on groups. Any other filter
  returns 400 with `scimType` `invalidFilter`.
- `startIndex` and `count` paging, at most 200 resources a page.
- `excludedAttributes=members` on groups.
- A weak `ETag` on each resource. A stale `If-Match` returns 412.
- `/ServiceProviderConfig`, `/ResourceTypes`, and `/Schemas`.

Each response is `application/scim+json`. Each error uses the SCIM error
schema.

A user `userName` is unique without case. The store enforces this rule, so
two concurrent creates of one `userName` give one 201 and one 409 with
`scimType` `uniqueness`. A rename to a held `userName` also returns 409. An
`externalId` compares exactly and is not unique.

The SCIM token has a request limit of its own.
`STARPORT_IDENTITY_SCIM_REQUESTS_PER_MINUTE` sets the requests that one
SCIM token can send in a minute. The default is 600. Zero also selects
600, and a negative value is refused. The limit applies when
`STARPORT_SECURITY_ENABLE_RATE_LIMITING` is off. A request limit that is set on the token
itself replaces this value. A request over the limit returns 429 with a
`Retry-After` header and the `X-RateLimit-*` headers.

A provisioned user has no session until the person authenticates through
the identity provider. The first arrival with a verified email equal to the
SCIM `userName` or primary email links that person to the user. The link is
permanent. A later arrival with the same email and a different provider
subject is refused. When SCIM creates a user whose email an existing
identity user verified, Starport adopts that user. Starport refuses to
adopt a user whose email is not verified.

A SCIM group is a team. The console shows the team, but it cannot rename
it, delete it, or change its members. The directory owns them. The console
can still set the team budget and its account grants.

The [identity role](#identity-roles) mapping also reads SCIM groups.
`STARPORT_IDENTITY_ROLES_ADMIN_GROUPS` and
`STARPORT_IDENTITY_ROLES_AUDITOR_GROUPS` match the group `displayName`
exactly, with case. A group change maps the role of each member at once,
and the audit log records each change as `user_role.map`.

Deprovisioning takes effect on the next request:

- `active: false` stops each session of the user at once. The user keeps
  its grants and teams, but no session can use them. `active: true` gives
  them back.
- `DELETE` removes the user with each team membership and account grant.
  Usage records and the audit log stay. If the person authenticates again,
  Starport makes a new user with no grants.

The audit log records each SCIM change. The actor is `key:<id>` of the SCIM
token. The actions are `scim_user.create`, `scim_user.update`,
`scim_user.delete`, `scim_group.create`, `scim_group.update`,
`scim_group.delete`, and `user_role.map`. Token issue and removal are
`scim_token.issue` and `scim_token.revoke`, with the admin as the actor.

### Rotation

```bash
starport auth rotate
```

Rotation writes a new secret to the token file and increases the generation.
A running gateway reads the token only at startup, so it continues to accept
the old token, its launch links, and its console sessions. Restart the gateway
after rotation. The restarted gateway derives every key from the new token, so
every earlier launch link and console session stops verifying. There is no
session list to walk and nothing to clear.

Rotate before you expose a gateway on a reachable address. The token printed
at first start has been in a terminal, and a terminal is scrollback, a tmux
buffer, a screen share, and a CI log. `starport auth status` reports whether
this machine's token has ever been rotated.

An unreadable token file is refused on every read path rather than replaced,
because minting over it would discard a secret the operator may still hold.
`starport auth rotate` is the deliberate exception: it repairs the file.

## Initialize Persistent State

For a persistent single-process installation, set the provider credentials and
start the gateway:

```bash
starport serve
```

`starport dev` without `--ephemeral` initializes the same root in the same way.
`starport serve` initializes the local root on the first run when all of these
conditions are true:

- The configuration has no master key.
- The setup state is absent: no configuration file and an empty data
  directory.
- The management mode is `local`.
- The listener host is a loopback address.
- The KV, SQL, file, and cache stores use the platform defaults.

Initialization writes the platform `config.env` file with mode `0600`. It
also creates one named identity, `local-admin`, in the platform Badger
directory. The command prints the new gateway API key once, before the
welcome. Save it in a password manager or secret manager. If it cannot write
the gateway key, it removes the new state so that you can retry.

After initialization, serve reads the new configuration file, writes the local
admin token, and starts the gateway. The process environment does not change.

When a condition is false, serve does not initialize. Configured storage,
shared or external management, and a network listener need their master key and
first identity before startup.

Initialization never replaces existing configuration or identity storage.
Create more gateway API keys in the console under Keys.

Provider inference credentials stay in the process environment or their
configured secret sources. Initialization does not select, copy, or persist
them.

If a setup transaction stopped before it completed, serve does not initialize
again. The error names the configuration file to inspect and the recovery
command. Inspect the file, then retry the transaction:

```bash
starport auth bootstrap --recover
```

The command completes the interrupted setup and prints the new gateway API key
once. If the interrupted run stored its key before it stopped, the command
completes the setup and prints no key. Then start the gateway and create a key
in the console under Keys. The command refuses a root that has no interrupted
setup transaction.

The default listener is `http://127.0.0.1:7827`. The Badger path is
`<data>/badger`, where `<data>` is the platform data directory. The
[path reference](site/configure/paths.md) gives the roots of each platform.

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
curl --fail http://localhost:7827/health/live
curl --fail http://localhost:7827/health/ready
```

Liveness reports whether the HTTP process responds.
Readiness returns `503 not_ready` when common authorization or catalog admission prerequisites are unavailable.
The probe uses memory. It does not contact providers, read caller records, or renew permissions.
Successful readiness does not guarantee that a particular account has credentials, permission, or budget.

Local and replicated deployments use host time and monotonic cache expiry for gateway authorization.
Using Valkey, PostgreSQL, or MySQL does not require native clock qualification.
Cached permission lasts at most 60 seconds from verification, including time spent loading policy.
The normal revocation-propagation target is two seconds with a reachable authority. Fleet qualification remains pending.

A known withdrawal immediately restricts affected new requests on the replica that observes it.
Refresh failure cannot extend a receipt. Expired or invalidated receipts require fresh evidence.
Already admitted streams may finish.

Host time governs absolute key and session expiry. Operators must keep that clock correct.
An internal authoritative catalog still requires its qualified clock and permission receipt.
An authorization cache deadline cannot replace that catalog contract.

Budget windows use the admission authority's time. Strict budgets still refuse unknown capacity.

`STARPORT_BUDGET_ADMISSION_MODE=atomic` is the default and the only supported budget mode.
Each provider attempt reserves capacity before dispatch. Uncertain provider charges retain their reservation.

Local quota leases, cached-balance admission, and disabled admission fail configuration validation.
These restrictions apply to standalone and shared deployments. They do not disable catalog or authorization caches.
A clock-dependent lease protocol must separately establish its required clock bounds.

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
create the first named identity directly:

```bash
starport auth bootstrap --name primary-admin
```

The command does not write a local configuration file. It opens the configured
Badger or Valkey service and refuses any identity repository that already
contains an identity. It also refuses a clean local root, because the first
run of `starport dev` or `starport serve` initializes that root. It prints the
new gateway API key once. Save the key in a secret manager before you start the
gateway.

If credential output fails, the command atomically releases the initial
identity and its setup claim. You can then run the command again.

Always check the command exit status. If a remote write has an uncertain
result, the command prints the candidate key before it reports the storage
error. Keep that key while you inspect the repository state.

## Inspect Configuration and Startup State

Show each managed path:

```bash
starport config paths
```

The report reads the same configuration as `starport serve`. It includes configuration, data, state, cache, runtime, baseline, database, and upload locations.
The command reads configuration without creating directories or opening databases. The selected storage backends determine which locations the runtime uses.
Use `starport config paths --json` to include selection origins and relative-path anchors.
Origins distinguish configuration files, environment values, Starmap fallbacks, root-derived paths, and changed Go overrides.

One authority supplies the deployment-scope catalog settings of a gateway. `STARPORT_CONFIG_MANAGEMENT` selects it:

| Value | Authority |
| --- | --- |
| `local` | The configuration file and the environment of each process. This is the default for Badger storage. |
| `shared` | One revision in the relational store, shared by every replica. This is the default for Valkey storage. |
| `external` | Like `local`. The effective report names an external controller that owns the file. |

Bootstrap values always stay local: the management mode, storage coordinates, deployment and instance identity, node paths, listeners, trust roots, and the master key.
Node-scope catalog values, such as the workspace and state directories, also stay local.
The shared configuration namespace is the deployment key prefix that `STARPORT_DEPLOYMENT_ID` derives. No setting overrides it.

Show each catalog setting with its authority:

```bash
starport config effective
```

The report gives each setting its semantic ID, redacted value, scope, winning authority, and origin.
It lists each local value that lost to the shared revision, with its origin and the `shared-authority` reason.
Under shared management it also reports the desired and applied revisions. Use `--json` for the full report.

Under shared management, startup reads the stored head after the relational store opens.
Startup refuses when no head exists for the deployment ID, and the error names `starport config init --shared`.
When the store holds heads for other deployment IDs, the error lists them. Check for a database that serves another deployment before you initialize.
Startup also refuses when the store is unavailable, or when the stored namespace differs from the namespace that the deployment ID derives. The error names the stored namespace and deployment ID.
A revision seals `STARMAP_CATALOG_SOURCE_API_KEY` and `STARMAP_CATALOG_SOURCE_TOKEN` with the master key. The checksum excludes them, and reports show only their presence.
Startup refuses when the master key cannot open a sealed value. The error names the setting, never the value.
No refusal falls back to local deployment values.
The gateway logs the namespace, desired revision, applied revision, and checksum before it reports ready.

After startup, each gateway reads the head every 30 seconds. A newer head changes only the desired revision.
The gateway keeps its applied revision until it restarts. If the store becomes unavailable, the gateway keeps the applied revision and reports it as retained.
A changed file or environment value never applies while the gateway runs.

Seed the first shared revision from the validated local deployment values:

```bash
starport config init --shared        # preview the namespace and checksum
starport config init --shared --yes  # write revision 1 and its audit record
```

Record an authority switch as a revision with an audit record:

```bash
starport config migrate --to shared
starport config migrate --to local --yes
```

A switch to `shared` seeds the revision from the local deployment values.
A switch to `local` records the final applied values and releases the shared authority. A shared-management gateway then refuses to start.

Change shared values with an apply. Edit the deployment values in the configuration file of the operator host, and then run:

```bash
starport config apply --operation config-change-42
```

The apply commits the next revision in SQL. On Valkey storage it then writes the applied policy record. It does not take the catalog refresh lease, so a running gateway cannot block it.
The next lease acquisition or renewal compares the record. A gateway whose applied checksum differs from the record cannot take or renew the lease.
A leader with another checksum loses the lease at its next renewal. The lease grant fences its in-flight publication.
Its catalog status reports `policy_mismatch`, and it keeps serving.
Restart each gateway to apply the new revision.

If the SQL commit succeeds and the record write fails, the error names the operation. Repeat only the fleet phase:

```bash
starport config apply --resume config-change-42
```

The same operation ID with different values refuses. To roll back, apply the previous values. The rollback is a new revision.
Each command prints the operation ID. When `--operation` is absent, the command generates one.
These commands change catalog deployment settings only. The configuration routes can change only source credentials of a shared deployment.

Use `starport config paths --files` to report file roles, selected backends, access requirements, and recovery rules.
The report marks inactive database paths as disabled and identifies shared KV, SQL, and object storage without connection credentials.
Accepted catalog generations use the selected KV backend. Each process keeps its private catalog runtime evidence under the runtime directory.
The embedded baseline export remains separate from that mutable state.

Workspace entries include adjacent projection receipts, replacement journals, writer locks, candidates, and backups.
Starmap supplies these file names and access policies to both products. Each entry retains the selected workspace origin.
Disabled workspaces have no sibling entries. Inventory and inspection do not authorize removal of recovery files.

Use `starport config paths --inspect --json` to add bounded filesystem metadata.
Set `--max-entries` to change the scan bound from 10,000 entries, up to 100,000 entries.
Inspection reads no data-file contents, opens no databases, takes no runtime locks, and changes no files.
It reports access conflicts and unverified access. It does not establish effective access, runtime ownership, readiness, or a consistent backup.

The report records the configuration access policy selected before the loader read the file.
This prevents a value inside the file from changing its reported access requirement.

Before an upgrade, run `starport config paths --legacy --json` to inspect previous default locations.
The report lists existing paths that the selected locations would leave behind. It reads metadata without opening databases or reading their contents.
Startup and local initialization refuse these conflicts before creating replacement stores. They preserve the old files, including conflicting or incomplete state.

Older versions keep local data under `<previous-config>/data/` and catalog runtime state under the XDG state root.
On macOS, the default primary configuration moves from `starport/config.env` to `starport/config/config.env` under Application Support.
Starport can move the earlier configuration and catalog runtime for an existing local installation.
Refer to [Locations of earlier releases](site/configure/paths.md#locations-of-earlier-releases) for the conditions.
The report names the exact old path, selected path, and configuration selector.

Set explicit paths to retain the previous locations while preparing a verified migration. Changing a selector does not copy files or prove migration completion.
Runtime ownership checks still apply. A retained runtime from another owner requires ownership migration before use.

Explicit roots and leaf paths keep their selected locations. Development storage and unselected database backends do not inspect legacy data.
Use `--legacy` separately from `--files` and `--inspect`. This command does not migrate or remove old state.

To move catalog runtime evidence, stop the gateway and use `starport migrate runtime`.
Keep the same catalog KV backend, deployment, instance, and scheduler identity throughout the move.
This procedure does not move Badger, SQLite, SQL services, uploaded files, or the authoring workspace.

Run these phases with the same `--operation`, `--source`, `--target`, `--journal`, and `--identity` values:

1. `prepare` records the source inventory and binds the journal to the original catalog KV store.
2. `stage` copies and verifies private staging files.
3. `publish` installs the target and retires the source runtime.
4. Save the absolute target in `STARPORT_CATALOG_STATE_DIR` and the retained identity in `STARPORT_SCHEDULER_IDENTITY` in the primary configuration file.
5. Save the unchanged KV selection in that file: `STARPORT_STORAGE_MODE` and either the absolute `STARPORT_STORAGE_BADGER_PATH` or `STARPORT_STORAGE_VALKEY_URL`.
6. For Valkey cluster mode, also save `STARPORT_STORAGE_VALKEY_CLUSTER_MODE`. Keep credentials in their configured secret source.
7. `complete` verifies the saved configuration, opens the replacement offline, and records completion.

All three path flags require absolute paths. Read the retained scheduler identity from the original runtime status.
Keep the original runtime selected in configuration through `publish`. Select the target only before `complete`.

Completion verifies the configuration again after opening the replacement. Environment-only target settings cannot complete the move.
Use `--json` for the phase result. The result reports `journal_directory` and `host_journal_directory` for the selected operation.
The command keeps the gateway stopped. With Badger, it leaves SQL closed.
With Valkey, it requires access to the existing PostgreSQL recovery witness.

The explicit journal directory contains Starmap recovery records and Starport's `starport-runtime/<operation-hash>/catalog-binding.json`.
The catalog KV store retains matching migration checkpoints under `catalog_migration:v1:`.
Preserve these records and the source files until the migration and recovery procedure permits removal.
If a phase fails, correct the reported cause and repeat that phase with the same operation values.
A different catalog store cannot resume the operation, even when it contains the same catalog generation.

The journal also binds the backend selection. A copied database at another path cannot satisfy the original operation.

Source acquisition uses Starport's cache root, including the session cache during development.
The models.dev HTTP cache uses `models.dev/`. Its managed Git checkout uses `sources/models.dev-git/`.
`STARPORT_CATALOG_ACQUISITION_SOURCES` selects permitted provider and metadata sources. An explicit empty value disables them all.
`STARPORT_CATALOG_ACQUISITION_ENABLED=false` stops scheduled acquisition only. The source refresh worker continues. Explicit refresh can still collect permitted sources.
Offline mode and internal authority continue to restrict explicit acquisition.

For a file catalog source, use an absolute `STARPORT_CATALOG_SOURCE_URL`.
Set `STARPORT_RELATIVE_PATH_BASE=config` to anchor relative paths under the configuration root.

Show the effective configuration without secret values:

```bash
starport config show
```

Validate the same effective configuration that `starport serve` loads:

```bash
starport config validate
```

Run passive startup checks:

```bash
starport doctor
```

Passive checks load configuration and Starmap facts. They also compile the
configured adapter and catalog intersection. They do not open configured
storage or send a provider inference request. A selected cloud identity or
direct secret reference can use its authentication network during credential
resolution.

Add `--probe` to open Badger or Valkey in read-only mode. This probe verifies
the current catalog generation and gateway identity state. Diagnosis never
writes storage and never returns a configured secret.

After an unclean Badger shutdown, the probe can require writable recovery. It
marks the storage and identity checks as skipped. Start and stop
`starport serve` cleanly, and then rerun the probe.

Badger does not support read-only mode on Windows. On Windows, the probe marks
the storage and identity checks as skipped. Use `starport serve` to verify the
normal writable startup.

### Configuration operations

The admin routes under `/api/v1/admin/config` read and save catalog settings. Each route requires the `admin` scope, except the three reads, which also accept `admin:read`.
The catalog routes table lists them. Each response uses `Cache-Control: no-store`.

The schema and effective routes read process memory only. They never open the store or a file.
The schema marks `config_management` as `migration-only`. The effective route returns the report of `starport config effective`.

The validate, test-connection, and save routes are writes. Each body names `operation_id`, `deployment_id`, `expected_revision`, and `edits`.
An edit maps a field-save key, such as `catalog_source_api_key`, or a Starport variable name to a value. A `null` value removes the setting.
A write checks the origin, the deployment, and the management mode before it reads a store or a file:

- A request with an `Origin` header must name the gateway's own origin. A cross-site request gets `403`.
- A console session write must send the `Origin` header.
- A `deployment_id` that does not name this gateway gets `403` with the `foreign_deployment` reason.
- External management refuses each write with `423`. Reads continue and name the external controller.

Validation writes nothing. It reports the changed setting keys and the revision that the save would write, or the refusal.
The connection test probes the catalog source with the edits applied. The result never holds a credential or the source address.

A save returns a receipt. The receipt names the operation, the deployment, the management mode, the actor, and the status.
`saved` is the revision that the save wrote. `applied` is the revision that this process serves.
The status is `saved` until a process starts with the new revision. A gateway applies a saved revision only at restart.
A receipt read by a process that cannot apply the revision states the cause in `activation_error`.
Read a receipt again at `GET /api/v1/admin/config/operations/{operation_id}`. An unknown operation gets `404`.

| Answer | Cause |
| --- | --- |
| `200` | A new save, or an exact retry of a saved operation. The retry returns the original receipt. |
| `409` | `stale_revision`: the expected revision is not current. The refusal names the expected and current revisions. |
| `409` | `operation_conflict`: the operation ID already names a different change. |
| `409` | `busy` or `incomplete`: another writer holds the file, or a local save did not finish. The message names the next step. |
| `422` | `migration_boundary`, `policy_change`, or `invalid_edit`. |
| `423` | `external_management`. |
| `503` | `schema_behind` or `unavailable`. |

Under local management, a save rewrites the single configuration file in its private directory. The expected revision is the SHA-256 checksum of the file.
An operation journal, `.starport-config-operations.json`, is kept next to the file. It makes a retry complete an interrupted save.
The file manifest lists the journal as `config-operation-journal`, and a backup captures it with the configuration file.
A local save refuses a setting that the process environment overrides. It also refuses when the gateway reads more than one configuration file.
A value with a quote, a line break, or a trailing backslash refuses.

Under shared management, the expected revision is the decimal head sequence. A save commits the next revision and its audit record in one transaction.
A field save can change only `catalog_source_api_key` and `catalog_source_token`. A change to the acquisition policy refuses with `policy_change`. Use `starport config apply` for it.
A save never migrates the relational schema. When the store is behind this binary, the save refuses with `schema_behind`.
Start a gateway of this version to migrate the store, and then save again.

No response holds a credential. A sealed value shows only as a presence marker, and the revision checksum identifies the revision.
Audit records name the setting keys and the revision, never a value.

The effective report also names where a save writes and where the process keeps its data:

| Field | Meaning |
| --- | --- |
| `target.kind` | `local-file`, `shared-revision`, or `external-controller`. The management mode selects it. |
| `target.path` | The local configuration file that a save rewrites. |
| `target.unavailable` | Why a local save refuses, for example more than one configuration file. Empty when a save can write. |
| `paths` | The effective directories and files, the deployment ID that a save names, and the origin of each path in `paths.origins`. |
| `storage` | One entry for each selected store (`kv`, `sql`, `blobs`): the `selection`, the `lifetime` (`process`, `local`, or `service`), and the local `location`. A service endpoint or credential never appears. |

The console Settings page shows this report in its Configuration section. The section groups the settings by task: Catalog source and Inference access. Every other setting, with the paths, the storage, and the caches, is under Advanced details.
Each setting shows its value, origin, and authority exactly as the report gives them. A sealed value shows only its presence marker.
Each edit control states its target before the save: `local file <path>`, `shared revision <n>`, or `external controller (read only, shows the diff)`.
The console then runs the check, the connection test, and the save through the routes above, and it shows the receipt or the refusal.

### Read the Running Gateway

A running gateway states what it is and how it runs at one admin route:

```bash
curl -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
  http://127.0.0.1:7827/api/v1/admin/info
```

The route needs the `admin` or `admin:read` scope. Every value comes from the linker, the
clock, or the loaded configuration. The gateway never guesses a fact it
cannot know. Such a field reads `unavailable`.

| Field | Meaning |
| --- | --- |
| `version`, `commit`, `build_time` | The release build stamp. A binary from a plain `go build` reads `dev` in all three. |
| `started_at`, `uptime` | When this process started, and how long it has answered, to the second. |
| `go_version`, `os`, `arch` | The toolchain and platform of the binary. |
| `storage.type`, `storage.relational` | The key-value store and the relational store the process opened. |
| `files.backend` | Where stored file bytes land, or `not configured` when the deployment stores no files. |
| `telemetry.metrics` | Who can scrape `/metrics`: `on`, `admin`, or `off`. |
| `telemetry.traces` | The collector host, or `null` when traces stay off. The path and any credential never appear. |
| `telemetry.usage_export` | The export `kind` (`off`, `file`, or `http`) and the records the sink `dropped`. |
| `guardrails.checks` | The guardrail names configuration turned on. |
| `guardrails.pii_mode` | What a PII finding does: `redact` or `refuse`. |
| `guardrails.moderation_model` | The catalog model the moderation route calls, or empty. |
| `retention.*_seconds` | The audit, file, and job asset retention windows. Zero means no expiry. |
| `webhooks` | The webhook summary this guide describes under Webhooks. |

The route never returns a configured secret, a provider credential, or a
receiver URL with its query string.

Each command accepts `--json` for stable machine-readable output. A failed
validation or diagnostic check returns a nonzero exit status.

## Client Base URLs

Use these substitutions in existing clients:

| Client contract | Base URL | API key |
| --- | --- | --- |
| OpenAI | `http://localhost:7827/v1` | A Starport gateway key |
| OpenRouter | `http://localhost:7827/api/v1` | A Starport gateway key |

Example OpenRouter-style request:

```bash
curl --fail-with-body \
  -H "Authorization: Bearer $STARPORT_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"openrouter/auto","messages":[{"role":"user","content":"Hello"}]}' \
  http://localhost:7827/api/v1/chat/completions
```

Each route reads its own scope:

- Chat needs `chat:write` or wildcard scope.
- Model discovery needs `models:read`.
- Embeddings need `embeddings:write`, `chat:write`, or wildcard scope.
- Reranking needs `rerank:write`. The scope stands alone, because a rerank
  request reads the caller's own documents.
- Image generation and image edits need `images:write`.
- Speech, transcription, and translation need `audio:write`.
- Video jobs need `videos:write` on each of their six routes.

A deployment with authentication disabled holds all of these, so the media
routes answer an unauthenticated caller exactly as the chat route does.

## Agent Surface

The CLI answers catalog questions offline from the embedded catalog:

```bash
starport models search gpt-4o --json
starport models show openai/gpt-4o-mini --json
```

`models search` matches every query word against model IDs, names, and
authors. It answers a compact summary: ID, name, context length, and token
prices. `models show` answers the full catalog projection for one exact model
ID. The projection carries prices, capabilities, modalities, and every
routable provider offering. Both commands read no configuration and no
network.

The binary also carries an agent skill that teaches a coding agent to
install, start, query, and diagnose this gateway:

```bash
starport agent setup
```

The command installs the embedded `SKILL.md` into a shared skills root. An
explicit `--dir` wins, then `$AGENTS_HOME/skills`, then `~/.agents/skills`.
Add `--print` to write the skill to standard output instead. Run the command
again after a CLI upgrade, so the installed skill tracks the installed
commands.

## Provider Configuration

Starmap owns each provider's exact ID, credential fields, ordered conventional
environment names, authentication profiles, endpoint templates, and service
metadata. Starport evaluates every catalog provider against that contract. It
checks `STARPORT_<PROVIDER>_<FIELD>` first, then the catalog's conventional
names. For example, `STARPORT_OPENAI_API_KEY` precedes `OPENAI_API_KEY`.
An explicitly empty or invalid selected value stops resolution.

`STARPORT_CREDENTIAL_SOURCES_ALLOW_STARMAP_FALLBACK=true` permits
`STARMAP_<PROVIDER>_<FIELD>` as the last inference fallback. The default is
`false`. Enable it only when the acquisition account may also pay for inference.
Explicit inference references precede environment discovery.

Retained installations compare the previous conventional-first selection with
the new selection before migration. Different complete credential profiles
block that provider until an operator selects explicit references or removes
the conflicting variables. Other providers can remain available.

Accepted policy versions persist under
`<state-root>/credentials/inference/<instance-id>/`. These private records
contain owner and policy identifiers, not credential values. Restart preserves
accepted decisions. Invalid records refuse initialization. Development scratch
mode uses ephemeral policy.

Request routing reads cached credential material.
Credential resolution reads policy files and secret sources.

Initialization creates gateway security and identity state. It never selects
or writes provider inference credential material. Runtime credential
resolution uses the catalog contract.

Starmap catalog acquisition uses an independent credential plane. Starport
never copies an acquisition credential into an inference request.

### Automatic discovery and refresh

During startup, Starport resolves each provider from its ordered
catalog-declared inference profiles. Deployment-owned material can come from a
static environment value, an explicit secret reference, or a catalog-declared
default cloud credential chain. An authentication-free profile needs no
material. A missing or failed provider credential does not block other
providers, account BYOK, or gateway readiness.

The provider reconciler repeats this work every minute by default. Set
`STARPORT_CREDENTIAL_SOURCES_RECONCILE_INTERVAL` to another nonnegative
duration. Set it to `0s` to disable interval reconciliation. The
`STARPORT_CREDENTIAL_SOURCES_RECONCILE_TIMEOUT` value bounds one source
operation.

An administrator can inspect the secret-free state or trigger the same shared
reconciliation work:

```bash
curl --fail-with-body \
  -H "Authorization: Bearer $STARPORT_API_KEY" \
  http://127.0.0.1:7827/api/v1/admin/providers

curl --fail-with-body \
  -X POST \
  -H "Authorization: Bearer $STARPORT_API_KEY" \
  http://127.0.0.1:7827/api/v1/admin/providers/refresh
```

The status response separates compiled adapter support, operator credential
state, and offering availability. It contains stable reason codes and no
credential material. A manual refresh returns revision numbers, whether the
runtime changed, configured provider IDs, and a failure count. Concurrent
manual and scheduled refreshes share one operation. Request cancellation
cancels that caller's wait and any source work that it owns.

Starport does not send a billable provider request during discovery. A
resolved credential becomes `ready` before a provider accepts it. The
first inference result can change credential state to authentication,
permission, quota, or billing failure. Offering failures remain separate.

A running Starport process does not receive environment changes from another
process. Restart Starport after you change an environment value. File and
remote secret sources can return new material during scheduled or manual
refreshes. The resolver keeps cache hits off the network and uses the source
lifecycle for renewal and expiry.

### Direct secret sources

For each catalog field, Starport derives a product name such as
`STARPORT_OPENAI_API_KEY`. Add `_REFERENCE` to select a direct secret source:

```bash
export STARPORT_OPENAI_API_KEY_REFERENCE='aws-secrets-manager:starport/openai#api-key'
```

This table defines the supported reference resources and source
authentication:

| Backend | Resource | Source authentication |
| --- | --- | --- |
| `gcp-secret-manager` | `projects/PROJECT/secrets/SECRET` or `projects/PROJECT/locations/LOCATION/secrets/SECRET` | Google Application Default Credentials |
| `azure-key-vault` | `https://VAULT_HOST/secrets/SECRET` | `DefaultAzureCredential` |
| `aws-secrets-manager` | A secret name or ARN | AWS default credential chain |
| `vault` | `MOUNT/PATH` for a KV v2 secret | Vault client environment |
| `openbao` | `MOUNT/PATH` for a KV v2 secret | OpenBao client environment |

The full grammar is
`backend:resource?version=VERSION#field`. The version is optional. A
`#field` suffix selects one exact top-level JSON string from Google, Azure, or
AWS. Without a field, these sources preserve the complete scalar payload.
Vault and OpenBao select one exact string field. Without `#field`, their KV v2
record must contain exactly one string value.

For Google, `VERSION` is a version number or alias. For Azure, it is the secret
version. For AWS, it is `VersionId`. Vault and OpenBao require a positive KV v2
version number.

Quote a reference that contains `#field` in a shell or environment file.

An explicit reference precedes conventional and product environment values.
It fails closed by default. To use ambient discovery only when the direct
source reports `not_configured`, set the derived fallback name to `true`:

```bash
export STARPORT_OPENAI_API_KEY_REFERENCE_FALLBACK_AMBIENT=true
```

Denied access, invalid material, source unavailability, timeout, and
cancellation never fall back. A reference contains resource identity only. It
must not contain credentials for the secret store. Starport uses the store's
default identity chain or client environment for that authentication.

Use `env:NAME` when an operator-chosen environment variable must override the
catalog's conventional ambient discovery. For example, this value makes
`TEAM_OPENAI_API_KEY` authoritative even when `OPENAI_API_KEY` is also set:

```bash
export TEAM_OPENAI_API_KEY="replace-with-provider-inference-key"
export STARPORT_OPENAI_API_KEY_REFERENCE='env:TEAM_OPENAI_API_KEY'
```

The selected explicit value must satisfy the catalog field contract. Starport
does not continue to an ambient value after an invalid explicit value. Set
`STARPORT_OPENAI_API_KEY_REFERENCE_FALLBACK_AMBIENT=true` only if an absent
`TEAM_OPENAI_API_KEY` can fall back to conventional discovery.

Use `file:/absolute/path` for a mounted or projected secret. The file must be a
nonempty regular file no larger than 1 MiB. Starport preserves every byte and
does not trim a trailing newline. The resolver detects these replacement
patterns without depending only on modification time:

- An in-place rewrite.
- An atomic file replacement or rename.
- A symbolic-link target swap.
- A Kubernetes projected-volume `..data` symbolic-link swap.
- Mounted-content replacement by a CSI driver.
- A secret-agent rerender that replaces the file.

Use a new material version for a deliberate rotation. Concurrent resolutions
share one refresh operation. A cache hit makes no file or network request.
Environment values that a wrapper injects belong to that child process. Restart
the process to receive a changed value unless the wrapper owns a supervised
restart policy.

### Secret-manager command wrappers

These wrappers can inject the catalog-declared conventional names, such as
`OPENAI_API_KEY`, without a Starport-specific integration. Authenticate and
select the wrapper project or environment first. Then use one of these verified
forms:

```bash
# Doppler
doppler run -- starport serve

# 1Password: .env.starport contains NAME=op://vault/item/field references
op run --env-file="./.env.starport" -- starport serve

# Infisical
infisical run -- starport serve
```

See the official command references for
[Doppler](https://docs.doppler.com/docs/cli),
[1Password](https://www.1password.dev/cli/reference/commands/run), and
[Infisical](https://infisical.com/docs/cli/commands/run). Apply each product's
least-privilege workload authentication and production lifecycle guidance.

Vault uses its standard client environment, such as `VAULT_ADDR`,
`VAULT_TOKEN`, and `VAULT_NAMESPACE`. OpenBao uses `BAO_ADDR`, `BAO_TOKEN`, and
`BAO_NAMESPACE`.

Starport resolves a direct reference before inference uses the material. It
caches the result in memory and refreshes it through the credential lifecycle.
A cache hit does not contact the secret store. By default, the next resolution
after five minutes refreshes direct-source material. Set
`STARPORT_CREDENTIAL_SOURCES_REMOTE_REFRESH_INTERVAL` to a different positive
duration. Starport never logs or serializes the returned material.

Stored account and shared credentials use a separate managed memory cache.
Warm reads do not fetch encrypted records or derive encryption keys.
Background refresh checks record revisions and shared grants. Unchanged records reuse decrypted material.

Local changes revoke existing handles. Each handle keeps its original validity deadline after refresh.
The gateway checks validity before applying credentials and before the HTTP attempt.

Configure these limits with the `STARPORT_CREDENTIAL_SOURCES_MANAGED_` prefix:

| Suffix | Default | Purpose |
| --- | --- | --- |
| `ENTRIES` | `1024` | Maximum resident selections |
| `SECRET_BYTES` | `16777216` | Maximum retained credential field bytes |
| `CONCURRENT_LOADS` | `4` | Maximum simultaneous source loads |
| `TENANT_CONCURRENT_LOADS` | `2` | Maximum simultaneous loads per account scope |
| `VALIDITY` | `5s` | Maximum age of a validated record snapshot |
| `LOAD_TIMEOUT` | `4s` | Deadline for one source load, including key derivation |
| `IDLE` | `1m` | Retention limit for unused selections |
| `REFRESH_INTERVAL` | `1s` | Background refresh scan period |

Validity cannot exceed five minutes. Load timeout and refresh interval must be shorter than validity.
Idle retention must cover validity. Tenant concurrency cannot exceed global concurrency.

All limits must be positive. Capacity refusals are retryable and do not select another credential role.
A disconnected replica refuses expired selections. It must read current storage before using them again.

Vertex AI needs a project ID, one location, and Google Application Default
Credentials:

```bash
export GOOGLE_CLOUD_PROJECT="replace-with-project-id"
export GOOGLE_CLOUD_LOCATION="us-central1"
```

Azure OpenAI needs a resource base URL. Select Azure
`DefaultAzureCredential` with this value:

```bash
export AZURE_OPENAI_ENDPOINT="https://replace-with-resource.openai.azure.com"
```

Set `AZURE_OPENAI_API_KEY` to select the catalog's static API-key profile.
Without that key, Starport uses the catalog's `azure-default` profile. Starport
refreshes default bearer tokens before expiry. Request cancellation also
cancels credential acquisition.

Ollama uses the catalog default `OLLAMA_BASE_URL` value when the environment
does not set it. You do not need a provider-specific CLI flag.

Starmap owns the model catalog. Only offerings from the active Starmap
generation and configured adapters are routable. A Starmap acquisition failure
does not add a static model list.

### The three provider credential sources

A request can be paid for out of three places. Two of them are the operator's
money and one is the account's. Only the last is BYOK.

| Source | Owner | Where it lives | Applied by |
| --- | --- | --- | --- |
| `environment` | the operator | this process's environment | starting the process |
| `shared` | the operator | encrypted storage, scope `*` | `POST /api/v1/providers/{provider}/credentials` to create, `PUT /api/v1/providers/{provider}/credentials/{credential_id}` to update, or the provider screen |
| `byok` | an account | encrypted storage, scope `account:<id>` | `PUT /api/v1/accounts/{account_id}/byok/{provider}`, or the account screen |

A **shared credential** belongs to the deployment. A provider can hold more
than one. Each shared credential is `open` to every account that a strategy
permits, or `granted` only to the accounts in its grant list. An operator
creates, updates, and rotates it over HTTP without a restart. It is not BYOK. An **environment
credential** cannot be changed over HTTP at all, because it lives in the
process the operator started.

`GET /api/v1/admin/providers` reports provider status. It needs the `admin`
or `admin:read` scope. The console
shows all three on the provider screen: what the environment holds, what the
operator applied, and which plane actually paid over the last hour.

The chat composer, the compare view, and each model page state chat
readiness for the model. Readiness is `ready` when a provider that serves the
model for chat completions holds a usable operator credential, and the
statement names that provider. It is `no credential` when no such provider
holds one. It is `not known` for a key that cannot read
`GET /api/v1/admin/providers`. Readiness counts operator credentials only, so
an account BYOK credential does not make a model ready. The models list keeps
every catalog model, also a model with no usable credential.

### Choosing between them

An account's `credential_strategy` decides the order. Set it on the account,
or set `provider_credential_strategy` in one gateway API key's metadata to
narrow the account's:

- `operator_first`: environment, then shared, then the account's own BYOK.
- `byok_first`: the account's own BYOK, then environment, then shared.
- `byok_only`: the account's own BYOK alone.

The default is `operator_first`. `byok_only` is how an operator withholds the
deployment's money from an account: it reads no operator plane and its external
missing-credential error is the same whether an operator credential exists or
not. A key may narrow its account's strategy and is refused if it would widen
it, so stamping a key cannot buy back a plane the account was denied.

Starport advances to the next source only when material is not configured or
when the provider reports an authentication, permission, quota, billing, or
rate-limit failure. Timeout, cancellation, and internal failures are terminal.
Each advance uses the existing total attempt budget. It does not create a
provider-health failure or a hidden retry budget, and an account's own BYOK
failure never moves shared provider state.

Every usage record names the source that paid, as `credential_source`. That is
how an operator sees an account drawing on the deployment's credential rather
than its own.

`STARPORT_CATALOG_ACQUISITION_ENABLED` and
`STARPORT_CATALOG_ACQUISITION_INTERVAL` control Starmap provider observation.
They update catalog facts. They do not control inference credential
reconciliation.
Use `STARPORT_CATALOG_WORKSPACE_PATH` for reviewed account facts, such as
Azure deployment names and local Ollama model mappings. Those facts enter a
durable Starmap generation before Starport makes the adapter routable.

### Approve a different inference origin

Set `STARPORT_<PROVIDER>_INFERENCE_BASE_URL` to send inference requests for one
provider to an origin that you approve, such as a relay. The provider part of
the name is the catalog provider ID in upper case. Change each hyphen to an
underscore.

```bash
STARPORT_OPENAI_INFERENCE_BASE_URL=https://relay.example.com
```

The value replaces the catalog base URL. Starport adds each catalog endpoint
path to it, so do not repeat a path segment that the catalog paths contain. For
OpenAI, the example above sends chat completions to
`https://relay.example.com/v1/chat/completions`.

Startup stops with an error when the value has one of these problems:

- It is not an absolute URL, or it contains a template variable.
- It contains user information, a query, or a fragment.
- It uses `http` for a host that is not local or private.
- It uses a scheme other than `https` or `http`.
- It names a provider whose endpoints use catalog bindings.

Starport permits plain `http` only for `localhost` and for loopback, private,
and link-local addresses. The error names the setting but does not show its value.
Startup reads the setting once. A catalog refresh does not change the approved
origin.

The setting has two limits. It applies only to environment credentials.
Shared credentials and account BYOK credentials always go to the catalog
origin, so the approved origin never receives them. The setting also does not
apply to a provider whose endpoints use catalog bindings, such as Azure OpenAI
or Ollama. Set the binding fields of that provider, such as `OLLAMA_BASE_URL`.

## Catalog Configuration

Starport reads one connected Starmap runtime. A deployment names one source
kind. The runtime holds a candidate, Starport validates that candidate against
its own routes, and the accepted head advances under a lease epoch. The
[deployment topologies guide](DEPLOYMENT-TOPOLOGIES.md) maps the five
topologies onto the settings below.

The five source kinds are `public`, `github`, `starmap`, `file`, and
`embedded`. A private source never falls back to the public channel. The
selected kind reaches Starmap exactly as the operator named it, and startup
fails rather than reads another source.

Catalog-acquisition credentials stay separate from inference credentials.
`STARPORT_CATALOG_SOURCE_API_KEY` speaks the Starmap protocol, and
`STARPORT_CATALOG_SOURCE_TOKEN` reads a GitHub release. Neither one pays a
provider. Configuration inspection redacts both values and the source URL.

### Catalog acquisition credentials

Provider acquisition reads the checked configuration sources that the loader selects.
It checks `STARPORT_CATALOG_<PROVIDER>_<FIELD>`, `STARMAP_<PROVIDER>_<FIELD>`, `STARPORT_<PROVIDER>_<FIELD>`, then conventional names from the catalog.
An explicit empty or invalid selected value stops fallback.
Inference credentials and account BYOK records remain outside this resolver.

Select a secret source with `STARPORT_CATALOG_<PROVIDER>_<FIELD>_REFERENCE`.
For example, `STARPORT_CATALOG_OPENAI_API_KEY_REFERENCE=env:CATALOG_OPENAI_KEY` selects a deployment environment value.
A `file:` reference selects a private secret file.

Direct secret managers use the Starmap acquisition reference formats.
An unavailable selected reference stops acquisition for that provider.
The corresponding `_REFERENCE_FALLBACK_AMBIENT=true` setting permits fallback only when the source reports no configured value.
It does not permit fallback after authentication, validation, or revocation errors.

Persistent installations retain policy records under `<state root>/credentials/catalog/<instance ID>`.
The file inventory reports this directory as `credential-policy` with owner-only access.
On upgrade, different old and new credential profiles cause a provider-specific conflict.
An explicit catalog reference or removal of the conflicting variable resolves that choice.
The resolver retains acceptance across restart without storing credential values in policy records.
Development sessions use the current policy without persistent policy history.

### The catalog settings

| Name | Default | Valid values | Interactions |
| --- | --- | --- | --- |
| `STARPORT_CATALOG_SOURCE` | `public` | `public`, `github`, `starmap`, `file`, `embedded` | `starmap` and `file` each need a source URL. Another value fails startup. |
| `STARPORT_CATALOG_SOURCE_URL` | empty | Safe source endpoint, or the file identity for the `file` kind | Required for `starmap` and for `file`. A `github` source treats it as an optional API base override, and the `public` and `embedded` kinds ignore it. A non-loopback endpoint uses HTTPS with a valid certificate chain, and it holds the versioned path, normally `/api/v1`. |
| `STARPORT_CATALOG_SOURCE_API_KEY` | empty | Starmap protocol credential | Starport sends it as `Authorization: Bearer <key>` to a `starmap` source. It is not a provider inference credential. When the source answers 401 or 403, the subscription stops. Correct the key and restart the gateway. |
| `STARPORT_CATALOG_SOURCE_REPOSITORY` | `agentstation/starmap` | GitHub repository | Read by the `public` and `github` kinds. |
| `STARPORT_CATALOG_SOURCE_CHANNEL` | `catalog/v2` | Attested channel name | Read by the `public` and `github` kinds. |
| `STARPORT_CATALOG_SOURCE_SIGNER_WORKFLOW` | empty | Expected GitHub workflow identity | An empty value selects the publisher preset. |
| `STARPORT_CATALOG_SOURCE_TOKEN` | empty | GitHub API token | Raises the hourly ceiling from 60 for each egress address to 5,000 for each token. It also reads a private repository. |
| `STARPORT_CATALOG_SOURCE_POLL_INTERVAL` | `1h` | Nonnegative duration | Each polling hop adds one interval to the freshness age. A push hop adds none. |
| `STARPORT_CATALOG_SOURCE_STARTUP_POLICY` | `prefer_source` | `prefer_source`, `require_source`, `require_authority`, `prefer_local` | `prefer_source` starts on the embedded baseline and adopts the source at the first successful read. `require_source` reads the source once at open and fails startup when that read fails. `require_authority` keeps diagnostics available and requires current authority permission before new inference. `prefer_local` starts from the retained catalog, or from the embedded baseline when no catalog is retained. It does not stop the source worker. With the default `STARPORT_CATALOG_SOURCE_REFRESH_MODE=automatic`, the worker reads the source soon after startup when the retained source layer is missing or old, and otherwise after one poll interval, and applies a newer generation. Set `STARPORT_CATALOG_SOURCE_REFRESH_MODE=manual` to apply a source generation only on an explicit refresh. |
| `STARPORT_CATALOG_SOURCE_AUTHORITY_ID` | empty | Stable authority identity | Required with `require_authority`; rejected with another startup policy. The source must be `starmap` and acquisition must be disabled. |
| `STARPORT_CATALOG_SOURCE_POLICY_ID` | empty | Stable policy identity within the authority | Required with `require_authority`; rejected with another startup policy. Both identities must exactly match the configured upstream authority. |
| `STARPORT_CATALOG_SOURCE_MAX_AGE` | `6h` | Nonnegative duration | The served-catalog age at which this instance counts its catalog as stale. A negative value fails startup. The runtime grades the channel `warn` above this age and `critical` above five thirds of it. The default gives `6h` warn and `10h` critical. |
| `STARPORT_CATALOG_SOURCE_MAX_HOPS` | `8` | Positive integer | Bounds the publication chain of a `starmap` source. Zero fails startup. |
| `STARPORT_CATALOG_ACQUISITION_ENABLED` | `true` | `true`, `false` | A false value stops scheduled acquisition only. The source refresh worker continues to read the source. Set `STARPORT_CATALOG_SOURCE_REFRESH_MODE=manual` to stop automatic source reads too. An explicit refresh can still run the permitted acquisition sources. To observe no provider at all, also set `STARPORT_CATALOG_ACQUISITION_SOURCES=` to an explicit empty value. |
| `STARPORT_CATALOG_ACQUISITION_INTERVAL` | `4h` | Nonnegative duration | `0s` means one observation at startup and no repeat. It has no effect while acquisition is off. |
| `STARPORT_CATALOG_WORKSPACE_PATH` | empty | Directory path | Holds the catalog files an operator supplies. It is never the state directory. |
| `STARPORT_CATALOG_STATE_DIR` | empty | Directory path | Names the process-local runtime state root. An empty value resolves to `<state>/catalog/runtime/<instance>`, where `<state>` is the platform state directory and `<instance>` is `STARPORT_INSTANCE_ID` (default `default`). The [path reference](site/configure/paths.md) gives the roots of each platform. Startup refuses a value equal to the workspace path. |
| `STARPORT_CATALOG_STARTUP_SPREAD` | `15m` | Nonnegative duration | Spreads the first source read of a fleet, so many instances that start together do not ask at one moment. |
| `STARPORT_CATALOG_TRANSFER_IDLE_TIMEOUT` | `2m` | Positive duration | Ends a transfer that stops making progress. It does not bound a stream subscription. |
| `STARPORT_CATALOG_TRANSFER_MAX_DURATION` | `60m` | Positive duration | Bounds one complete body transfer. Zero fails startup, because a transfer with no bound never ends. |
| `STARPORT_CATALOG_REFRESH_TIMEOUT` | `0s` | Nonnegative duration | An added cap on one refresh run. `0s` adds no cap, and the two transfer bounds alone end a run that does not progress. |

### Internal authority qualification

The `require_authority` policy binds catalog permission to one authority and policy identity.
An embedded catalog can supply diagnostics at cold startup, but it cannot grant inference permission.
Cached responses and each new provider attempt require permission for the accepted catalog.
An already admitted stream can finish after permission expires or a known withdrawal.
New requests, retries, queued batch lines, and cache delivery require current permission.

Completed catalog operations report `permission_at_completion`.
Its `new_attempts_allowed` field records catalog permission when the operation ended.
Credentials, budgets, and routing rules can still refuse an attempt.

Its `admitted_streams_may_finish` field reports that catalog withdrawal does not cancel admitted streams.
These fields also appear after a failed replacement that retains catalog metadata.
They describe the completed operation. Read current catalog status for current permission.

Starport permits at most four current, retained, or prepared runtime generations.
An update that reaches this limit reports `runtime_generation_capacity` before durable catalog acceptance.
Retained requests can finish. Retry the update after a retained request releases its generation.
A permission withdrawal still blocks new inference while replacement waits for capacity.

Authority mode needs current permission and qualified clock evidence before it permits inference.
The permission clock defaults to disabled. Select `native` only after qualifying the host time service and its error bounds.
Starmap validates those bounds and owns the background monitor. Startup and shutdown manage that monitor with the catalog runtime.

Failed observations clear cached clock evidence. Diagnostics remain available while new inference waits for valid permission and clock evidence.
Permission checks read the cached sample and elapsed counter. They do not query the time service.

All clock settings belong to one node and require restart after a change.
The loader reads the same names with a `STARMAP_` prefix as fallback aliases.
Process environment values precede file values. Within each source, the `STARPORT_` name precedes its `STARMAP_` alias.
An explicit empty value does not select an alias. Changing the catalog source does not change clock settings.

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

Windows requires all three Windows bounds. Other supported hosts can accept a complete Windows profile in shared configuration.
Configuration validation does not prove the declared bounds. The deployment must qualify its time service separately.
The production catalog plan retains platform qualification, delivery checks, and merge evidence.

### The removed catalog settings

The local-or-remote catalog choice is gone. One connected runtime reads one
source, so the names that selected a remote publication and a separate local
refresh schedule carry no meaning. A removed name has no runtime alias.
Startup fails and names the replacement, because a silent skip would leave an
operator believing a setting still applies.

| Removed name | Replacement | Reason |
| --- | --- | --- |
| `STARPORT_CATALOG_REFRESH_ON_START` | `STARPORT_CATALOG_ACQUISITION_ENABLED` | The connected runtime always reads its source at startup. |
| `STARPORT_CATALOG_REFRESH_INTERVAL` | `STARPORT_CATALOG_ACQUISITION_INTERVAL` | Provider observation owns its own schedule. |
| `STARPORT_CATALOG_REMOTE_URL` | `STARPORT_CATALOG_SOURCE_URL` | One source setting replaces the local and remote choice. |
| `STARPORT_CATALOG_REMOTE_API_KEY` | `STARPORT_CATALOG_SOURCE_API_KEY` | One source setting replaces the local and remote choice. |
| `STARPORT_CATALOG_REMOTE_ACTIVATION_INTERVAL` | `STARPORT_CATALOG_SOURCE_POLL_INTERVAL` | The source reports a new publication instead of a poll loop. |

### The workspace and the state directory

The workspace holds catalog files an operator writes and reviews. Starmap
reads that directory as a local source. The layout is:

```text
<workspace>/
  providers.yaml
  providers/<provider-id>/models/<model>.yaml
  providers/<provider-id>/logo.svg
  authors/<author>/models/<slug>.yaml
```

`providers.yaml` names each provider. Each provider model file carries the
exact provider model ID. Each author model file carries the canonical model
identity, and a provider model file links to it with `model: author/slug`.

The state directory is a different idea. It holds the state the connected
runtime retains: the layer store, the instance identity seed, and the source
discovery record. Two processes that share a seed derive one instance identity,
and the runtime lease then fences nothing. A workspace can sit on a volume a
fleet shares, so the state directory is never the workspace path and never a
shared volume. Keep it on local disk, one directory for each process.

```bash
export STARPORT_CATALOG_WORKSPACE_PATH=/srv/starport/catalog
export STARPORT_CATALOG_STATE_DIR=/var/lib/starport/catalog-state
```

An empty `STARPORT_CATALOG_STATE_DIR` resolves to
`<state>/catalog/runtime/<instance>`. `<state>` is the platform state
directory, and `<instance>` is `STARPORT_INSTANCE_ID`, which defaults to
`default`. The [path reference](site/configure/paths.md) gives the roots of
each platform. A process with no home directory cannot resolve its paths and
refuses to start. Set `STARPORT_HOME` to give it one root. An ephemeral development gateway
keeps its default catalog state in the session scratch directory and removes it
on exit.
It leaves nothing under the user state root.

### Generation procedures

Starport keeps two pointers over shared immutable generation records. The
candidate is the newest generation the runtime holds. The accepted head is the
newest generation that passed the complete Starport route, connector, and
credential transaction. A refused candidate leaves the accepted head in place,
so the routes, the connectors, and the response-cache identity do not change.

Read the accepted head and the validation state:

```bash
curl --fail-with-body \
  -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
  http://127.0.0.1:7827/api/v1/admin/catalog/status
```

`provenance.effective` names the accepted head this gateway routes on.
`route_validation.state` reads `none`, `pending`, `accepted`, or `refused`.
`route_validation.candidate` names the newest candidate, and
`route_validation.rejected` names the refusal.

Start a refresh. The route answers `202` with the run that carries the work,
and a second caller joins the run in flight:

```bash
curl --fail-with-body -X POST \
  -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
  http://127.0.0.1:7827/api/v1/admin/catalog/refresh
```

Read the run through the `Location` header, and cancel a run that no longer
serves the deployment:

```bash
RUN_ID="<run_id>"
curl --fail-with-body \
  -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
  "http://127.0.0.1:7827/api/v1/admin/catalog/refreshes/$RUN_ID"

curl --fail-with-body -X DELETE \
  -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
  "http://127.0.0.1:7827/api/v1/admin/catalog/refreshes/$RUN_ID"
```

To pin a generation, set `STARPORT_CATALOG_GENERATION_PIN` to the ID of a
retained generation. The runtime then serves that generation and refuses each
catalog change until you replace or clear the pin.
`STARPORT_CATALOG_SOURCE=embedded` only selects the catalog in the binary as
the source input. It does not pin a generation, and acquisition keeps its own
schedule. To roll back to a known generation,
set `STARPORT_CATALOG_SOURCE=file`. Point `STARPORT_CATALOG_SOURCE_URL` at the
saved payload, and restart. The accepted head is the restart bootstrap in
every case, so a gateway that cannot reach its source still routes. To check
the durable accepted generation, run `starport doctor --probe`. It opens the
configured storage in read-only mode and reads that generation with no source
request. When Badger needs recovery, or when the platform has no read-only
Badger inspection, it skips the storage checks. A plain `starport doctor`
opens no storage. In these two cases, the command checks the catalog in the
binary, or in the workspace path when one is set.

### Baseline promotion

A fleet keeps its retained catalog baseline when you deploy a new binary. To
make the packaged baseline of the new binary the retained fleet baseline, use
an explicit promotion. Promotion is fleet-only. It needs Valkey and
PostgreSQL storage. A local deployment refuses the two commands because it
serves the baseline of its binary.

The gateway that holds the publication lease executes the promotion. The
command records a request in shared storage and waits for the outcome. It
never takes the lease and never opens the state directory of a gateway. It
starts no gateway and adds no HTTP route. Thus you can run the command on any
host that has the fleet configuration and the new binary, and the gateways
continue to run.

Promote in this sequence:

1. Upgrade the gateways to the new binary with a rolling restart. The fleet
   keeps its retained baseline during the upgrade.
2. Make sure that a gateway of the new binary holds the publication lease.
   The leader promotes only the packaged generation of its own binary.
3. From any host that has the fleet configuration and the new binary, read
   the baseline status and promote.

Compare the packaged baseline with the retained baseline:

```bash
STATUS=$(starport catalog baseline-status --json)
jq '{packaged, retained, head_revision, promotable, refusal}' <<<"$STATUS"
```

The report names the deployment, the `packaged` and `retained` generation IDs
and checksums, the `head_revision`, and the `promotable` verdict. When the
verdict is `false`, `refusal` gives the reason. The command reads shared
storage without a write and does not take the lease. It replays the fleet
head in a temporary directory and removes that directory when it stops. Run
it with the catalog configuration of the fleet. With a different catalog
configuration, the command cannot replay the fleet head, and it refuses to
report the retained baseline.

Before the first gateway starts, the fleet has no head. Then the command
exits with status `0`. The report has only the deployment, a `head_revision`
of `0`, and a `refusal` that says that the fleet has no head. Start a gateway
to publish the first fleet head.

Promote the packaged baseline with the `head_revision` from the status:

```bash
HEAD_REVISION=$(jq -r '.head_revision' <<<"$STATUS")
starport catalog promote-baseline \
  --operation-id "promote-2026-10-02" \
  --expected-revision "$HEAD_REVISION" \
  --json
```

The operation ID is your stable name for the promotion. It has 1 to 128
letters, digits, `.`, `_`, `:`, or `-`. The ID binds the deployment, the
expected head revision, and the packaged generation ID. Use the
`head_revision` value from `baseline-status`. The leader also accepts the
head before its own takeover republication. Without `--expected-revision`,
the leader accepts the head that it observes.

The command writes the request with the packaged generation ID of its binary
and prints the gateway that holds the lease. The leader reads the request at
its next lease renewal and executes it. The command reads the request about
every 2 seconds until the leader writes the outcome. The `--wait` flag sets
the maximum wait. The default is 3 minutes. Progress lines go to the error
stream, so the `--json` output contains only the receipt.

A request stays recorded for 10 minutes. The fleet keeps one request for each
deployment. While a request is pending, a request with a different operation
ID is refused, and the refusal names the pending operation ID. A command with
the same operation ID continues the wait on the recorded request.

When the wait ends before the outcome, the command exits with status `1`. The
request stays recorded until its lifetime ends. Run the command again with
the same operation ID to continue the wait. When no gateway leads the fleet,
the command says so. Then start a gateway with the new binary. The new leader
executes the request while the request is recorded.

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
stays pending, and the new leader executes it. If the command or its host stops before the
command reads the outcome, you have no receipt. Then run `baseline-status`.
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

The safe summary is an allowlist and not a redaction. It carries the generation
identity, the age, the usable verdict, and the freshness grade. It also carries
the source kind, the fallback verdict, the provider and model counts, and the
next update time.
It carries no source address, no source identity, no publication chain, no
lease, no run identifier, and no failure reason. Those values reach the admin
status route alone. A gateway with no catalog answers the safe route with a
sanitized `503`.

The console catalog panel states the effect of Refresh sources before the
click. After the click it reads the run at
`GET /api/v1/admin/catalog/refreshes/{run_id}` until the run closes, and it
shows the run state: Queued, Running, Done, Failed, or Canceled. The panel does
not pin a generation. It points to the generation pin in Settings,
Configuration. The console shows no removal targets. Starmap owns removal and
rename behavior.

The discovery route uses one accepted generation and the current key and account policy.
Missing provider credentials do not remove permitted entries.
It returns model names and descriptions, offering identities, declared operations, lifecycle, availability, and current routable operations.
Routable operations do not establish permission or usable credentials for the caller. Credential readiness remains `unknown`.

Discovery does not contact providers or secret managers. It reloads identity records before projection and before delivery.
A policy change, unreadable identity record, or authority withdrawal causes a sanitized `503` response without catalog facts.
Responses use `Cache-Control: no-store`. Existing compatibility model lists retain their membership contract.

Reader summaries count permitted providers with accepted offerings and permitted routable model definitions.
The change feed filters model IDs, offerings, and prices through current caller permissions.
The feed omits historical records outside current permitted membership, including removed private records.
Use the discovery snapshot to reconcile current membership.
The reader feed's `semantically_equal` field reports whether its listed changes are empty.
A generation mismatch produces a sanitized `503` with `Retry-After: 30`.

Canonical aliases use the retained request generation.
An active alias resolves to its current canonical target, and model details return that target ID.
The caller still needs permission for the target. Permission for an alias spelling alone does not grant target access.
An explicitly removed alias returns `404` with `not_found_error` for model details in both API families.

OpenAI places the reason in `error.type`.
OpenRouter uses `error.metadata.error_type` and numeric `error.code`.

Alias removal affects new requests. A retained request snapshot keeps its earlier mapping, subject to current authority checks.
Aliases do not expire with time.
Starport refuses activation when a canonical alias conflicts with an exact provider route.

### Freshness alert rules

The server evaluates freshness and serves the verdict. An alert reads that
verdict. It does not compute an age from a timestamp, because the server owns
the grade. The closed grade set is `current`, `warn`, `critical`, and
`unknown`. Freshness measures the propagated channel time through every hop,
and local acquisition never resets it.

| Alert | Condition | Severity | Meaning |
| --- | --- | --- | --- |
| Catalog stale | `freshness.catalog` is `warn` for 30 minutes | warning | The source is late or a hop is slow. |
| Catalog critical | `freshness.catalog` is `critical` | page | The served facts are old enough to misprice a request. |
| Channel stale | `freshness.channel` is `warn` or worse for 30 minutes | warning | The upstream publication chain is late. |
| Source check stale | `freshness.source_check` is `critical` | warning | This instance did not reach its source. |
| Fallback active | `runtime.fallback` is true 15 minutes after startup | warning | The gateway serves the embedded baseline. |
| Candidate refused | `route_validation.state` is `refused` | warning | A candidate failed Starport route validation. |
| Freshness unknown | `freshness.catalog` is `unknown` for 30 minutes | warning | The runtime reported no grade. |

Poll `GET /api/v1/admin/catalog/status` with an admin gateway key and read
`freshness.catalog`, `freshness.channel`, `freshness.source_check`,
`runtime.fallback`, and `route_validation.state`. The gateway serves no
catalog metric on the Prometheus scrape, so a JSON probe owns these rules.

Pair each rule with the operator action. A `critical` grade with
`runtime.fallback` false means the accepted head still routes and the source
is late. A `critical` grade with `runtime.fallback` true means the gateway
serves the embedded baseline, and the deployment needs its source back.

## Storage Modes

Badger is the default for one process:

```text
STARPORT_STORAGE_MODE=badger
STARPORT_STORAGE_BADGER_PATH=/absolute/path/to/starport/data/badger
STARPORT_STORAGE_BADGER_SYNC_WRITES=true
```

Stop Starport before copying a Badger directory for backup or restore. Keep
the directory on persistent storage.

Persistent configuration now defaults `SYNC_WRITES` to `true`.
An explicit `false` remains effective and produces a startup warning about acknowledged-write loss after a host failure.
Check this setting when upgrading an installation that relied on the previous asynchronous default.
Ephemeral development mode uses memory and reports synchronous disk writes disabled.

`STARPORT_STORAGE_BADGER_COMPRESSION` selects `none`, `snappy`, or `zstd`. The default is `snappy`.
`STARPORT_STORAGE_BADGER_GC_INTERVAL` defaults to `5m` and controls value-log collection attempts.
`STARPORT_STORAGE_BADGER_GC_DISCARD_RATIO` defaults to `0.5` and must be greater than zero and less than one.
Memory and read-only modes do not start background collection.

The adapter uses a 256 MiB block cache and five 64 MiB memtables.
These values describe engine capacities, separate from application caches and measured process memory.
They do not promise host power-loss recovery. That qualification remains separate.

Shared deployments require Valkey, PostgreSQL, and shared object storage for file bytes.
Selecting Valkey with local SQLite or local file bytes fails configuration validation.
Cluster mode remains unsupported.

Set `STARPORT_DEPLOYMENT_ID` to the same identity on every replica of one deployment.
Durable keys and notification channels include that encoded identity and a schema version.
Changing the identity selects different storage. It does not rename or migrate existing records.

Adopt a populated shared deployment only through [Populated adoption in place](RECOVERY.md#populated-adoption-in-place).
Fence every writer before the adoption. A caller string or a captured control is not a fence.
A database number or key prefix does not isolate service memory, eviction, persistence, or failure.

Use a TLS endpoint for durable KV:

```text
STARPORT_STORAGE_MODE=valkey
STARPORT_STORAGE_VALKEY_URL=valkeys://valkey.example:6379/0
STARPORT_STORAGE_VALKEY_USERNAME=starport
STARPORT_STORAGE_VALKEY_CA_FILE=/etc/starport/certificates/valkey-ca.pem
```

Supply `STARPORT_STORAGE_VALKEY_PASSWORD` through the deployment secret source.
Explicit username and password fields can supply values absent from the URI.
Conflicting URI and field values fail configuration validation without exposing either value.

The optional CA file selects trust roots for this connection. Without it, TLS uses system trust roots.
TLS always verifies the server identity. URI query options and fragments are invalid.

`rediss://` also selects TLS. Plaintext endpoints require a loopback host or explicit `STARPORT_STORAGE_VALKEY_ALLOW_INSECURE=true`.

These settings use the `STARPORT_STORAGE_VALKEY_` prefix:

| Setting | Default | Effect |
| --- | --- | --- |
| `MAX_CONNECTIONS` | `50` | Maximum live sockets across the client pipeline and pools. Minimum: two. |
| `MIN_IDLE_CONNS` | `10` | Idle connections retained per pool during cleanup. Must be less than the maximum. |
| `DIAL_TIMEOUT` | `5s` | Bounds socket admission, connection setup, and TLS negotiation. |
| `READ_TIMEOUT`, `WRITE_TIMEOUT` | `3s` each | Equal values select one command deadline. An earlier caller deadline remains effective. |
| `IDLE_TIMEOUT` | `5m` | Pool cleanup interval. The pool retains its configured minimum. |

The adapter disables transparent command retries. A failed write can have an uncertain outcome.
Use the owning operation's recovery procedure before retrying a mutation.
Apply the Valkey service's backup, access-control, and failover procedures.
The optional response cache requires a separate service from durable KV.

Follow the [fresh fleet initialization procedure](FLEET_INITIALIZATION.md) before the first shared catalog startup.
Existing or restored deployments require migration or recovery instead.

## File Storage

Starport stores a document once and lets a chat request name it. The record
goes to the configured `KVStore`. The bytes go to a separate backend.

### The routes and their scopes

| Route | Scope | Meaning |
| --- | --- | --- |
| `POST /v1/files` | `files:write` | store one file |
| `GET /v1/files` | `files:read` | list the account's files |
| `GET /v1/files/{file_id}` | `files:read` | read one file record |
| `DELETE /v1/files/{file_id}` | `files:write` | delete one file |
| `GET /v1/files/{file_id}/content` | `files:read` | read the stored bytes |

Every route scopes its answer to the calling credential. There is no route that
lists across accounts, so an operator reads another account's files with that
account's credential.

An upload is `multipart/form-data` with a `file` part and a `purpose` part.
Starport accepts three purposes: `user_data`, `vision`, and `batch` for a
JSONL batch input. It refuses any other value and names the set it accepts in
the refusal. `batch_output` is a purpose that only the server writes, so the
upload route refuses it.

### Retention and size

```text
STARPORT_FILES_MAX_UPLOAD_BYTES=536870912
STARPORT_FILES_RETENTION=720h
STARPORT_FILES_SWEEP_INTERVAL=1h
```

The upload bound defaults to 512 MiB. The retention window defaults to 30 days,
and a sweep deletes expired files every hour.

An upload can ask for a shorter window with the `expires_after[anchor]` and
`expires_after[seconds]` form fields. Starport refuses a request under one hour
and a request longer than the deployment window. A caller therefore shortens
retention and never extends it.

`STARPORT_SERVER_MAX_REQUEST_SIZE` does not apply to `POST /v1/files`. The
upload route carries its own bound: `STARPORT_FILES_MAX_UPLOAD_BYTES` limits the
complete multipart body, which includes the form fields and the file.

An account also carries a stored-byte bound. Set it as `stored_bytes` on the
account limits or on a gateway API key, and the tighter of the two applies. The
gateway answers a full account with HTTP 413 and tells the caller to delete a
file to make room. A stored-byte bound is a level and not a rate: an upload
raises it and a delete lowers it, and no interval resets it.

Each file has a durable byte claim in the same KV store as its metadata.
Cleanup releases that claim once, after the blob backend confirms retirement. Concurrent cleanup
and lost acknowledgments cannot release another file's capacity. A failed
release keeps the deleting record for the next sweep.

An abandoned preparation can hold capacity for ten minutes. Recovery then
closes its unattached claim. Attached files follow normal file retention.
Missing or invalid accounting state refuses new uploads. Do not delete quota
keys to restore capacity.

File schema 5, batch schema 5, and byte-accounting schema 2 require
coordinated migration. That migration is not yet qualified.

File bytes use immutable publication in the `retained-v1` blob namespace.
An exact retry verifies existing content. Cleanup replaces live content with a
permanent retirement marker, including when no content exists yet. A lost
retirement acknowledgment retains the file record and byte claim for recovery.
Each cleanup pass handles at most 256 records and preserves its continuation.

Include retirement markers in backups. Do not apply object expiration or manual
deletion to current objects in `retained-v1`. Removing a marker can allow an old
writer to recreate content.

File payload quotas exclude marker overhead,
filesystem staging, incomplete multipart uploads, and noncurrent object versions.
Budget and monitor these backend costs separately. Marker reclamation is not yet available.
A time limit alone does not prove that an old writer cannot resume.

The shared backend requires conditional creation on both `PutObject` and
`CompleteMultipartUpload`. It uses a real retirement object because an S3 delete
marker permits conditional creation. Local tests cover a versioned MinIO bucket.
Other S3 services, native platform behavior, staging recovery, and the complete
shared-storage production recipe still require qualification for this candidate.

Before new file allocation or video dispatch, Starport checks byte-publication
capability. An object-store client runs one bounded probe before accepting this
work. The probe checks single-part and multipart creation, retained content,
and refusal to replace retirement markers. The constructor does not probe the
bucket. General gateway readiness and unrelated text requests remain independent.

Successful checks stay in process memory for that configured client. Concurrent
first requests share the probe. Failed checks refuse affected requests and permit
a later retry after one second. File and video responses return HTTP 503 with a
storage-capability message. Logs retain the underlying cause.

Repair endpoint
permissions or conditional-write support before retrying. Restart after changing
backend semantics so the client checks them again.

The probe writes small objects and retains up to four identities per attempt.
Preserve their retirement markers. Configure incomplete-multipart-upload cleanup
for interrupted probes. The probe uses a small final part, which has no minimum
size under the S3 multipart contract. See [Amazon S3 limits](https://docs.aws.amazon.com/AmazonS3/latest/userguide/qfacts.html).
A successful probe does not qualify physical erasure, backups, every server
behind a load balancer, or future storage availability.



### Choosing a backend

The default writes to the platform data directory:

```text
STARPORT_FILES_BACKEND=filesystem
# STARPORT_FILES_PATH=/absolute/path/to/starport/data/files
```

Keep that directory on persistent storage and include it in the same backup
procedure as the Badger directory.

Use an S3-compatible bucket for multiple nodes:

```text
STARPORT_FILES_BACKEND=objectstore
STARPORT_FILES_OBJECT_STORE_BUCKET=starport-files
STARPORT_FILES_OBJECT_STORE_REGION=us-east-1
STARPORT_FILES_OBJECT_STORE_ACCESS_KEY_ID=...
STARPORT_FILES_OBJECT_STORE_SECRET_ACCESS_KEY=...
# STARPORT_FILES_OBJECT_STORE_ENDPOINT=https://account.r2.cloudflarestorage.com
# STARPORT_FILES_OBJECT_STORE_PREFIX=production/
```

The object store reaches AWS S3, Cloudflare R2, MinIO, and Backblaze B2
buckets. Set the endpoint for a bucket that AWS does not host. Set the prefix
to share one bucket between two deployments.

An incomplete object-store selection refuses startup. Starport does not fall
back to the filesystem, because a second node would then answer for bytes the
first node holds alone.

`GET /api/v1/admin/info` reports the selected backend as `files.backend`, and
the console settings page shows the same value. A deployment with no file
storage reports `not configured`.

## Reranking

A rerank request scores a list of documents against one query and returns them
in relevance order. It generates no message, so a rerank model answers no chat
turn and appears in no chat model picker.

### The routes and the scope

```text
POST /v1/rerank
POST /api/v1/rerank
```

Both need `rerank:write`. The scope stands alone. A rerank request reads the
documents the caller sent rather than a stored one, so neither `chat:write` nor
`files:read` covers it.

The two paths plan one route and reach one provider. They differ at the wire.
The OpenAI path takes `return_documents` and echoes the ranked text only when
the caller asks. The OpenRouter schema echoes the text on every result and has
no flag.

### The request and the answer

A request names a model, a query, and the documents. `top_n` bounds how many
results come back. A result carries the index of the document in the caller's
list, its relevance score, and the text when the protocol states it.

The gateway refuses a request whose document count is over the bound the chosen
offering publishes. The refusal names the model and the count, which are the two
things the caller can change.

### Where the price comes from

Starmap owns the `rerank` operation, the offerings, and the price. Two billing
bases exist, and an offering states which one it uses.

- A `search-unit` basis bills one query against a bounded document count.
  Cohere meters this and publishes no token price at all.
- A `token` basis bills the tokens the provider read. Voyage meters this.

The basis decides which price the gateway reads. An offering that publishes no
price in the unit it bills loses its rerank operation before planning, so no
turn reaches it. A zero cost would let an account rerank without limit.

The usage record carries `search_units` beside the token counts. Two separate
budget checks apply before the provider call:

- A precheck uses the lowest search unit price in the generation, because the
  planner chooses the offering afterward. It refuses a turn that the budget
  cannot pay at that floor.
- After the planner selects an offering, the router computes a token bound
  from the query, the documents, and the offering limits. With a spend budget,
  it also values that bound at the offering price. It reserves the bound, and
  when the budget cannot hold it, the router refuses the attempt before
  dispatch. This check also applies to a token-billed offering.

When a budget requires spend admission and the selected offering has no known
valuation, the router refuses the attempt.

## Document Parsing

A chat request attaches a document and names the `file-parser` plugin. Starport
turns the document into text before the chat model sees it, so a model that
reads no files still answers about one.

```json
{
  "model": "openai/gpt-4.1",
  "plugins": [{ "id": "file-parser", "pdf": { "engine": "native" } }],
  "messages": [
    {
      "role": "user",
      "content": [
        { "type": "text", "text": "What is the amount due?" },
        {
          "type": "file",
          "file": { "filename": "invoice.pdf", "file_id": "file_abc123" }
        }
      ]
    }
  ]
}
```

A part carries its bytes as `file_data` or names a stored file as `file_id`.
The file store that `## File Storage` above configures owns the stored one.

### The two engines

| Engine | What it does | What it costs |
| --- | --- | --- |
| `native` | reads the text layer inside this process | nothing |
| `recognition` | sends the page to a model that serves `documents-recognition` | published page or token rates |

A request that names no engine gets `native`. A request that names no plugin
leaves the document to the chat model. That asks a different question, and it
is not the same as asking for the native engine.

The gateway refuses an engine outside those two names with HTTP 400, and the
refusal carries both names. It refuses a plugin identifier outside
`file-parser` the same way. OpenRouter publishes two more engine names that
reach vendors this catalog does not serve. Accepting one of them and reading
the page some other way would report work this deployment never did.

The native engine reaches no network address. It refuses a document over 200
pages, and it refuses an extraction that runs past 15 seconds. A document with
no usable text layer reads as scanned, and a caller that wanted its contents
asks again with `recognition`.

### Recognition billing

Starmap owns the `documents-recognition` operation, billing basis, and prices.
Each offering declares `billing.recognition.basis` as `pages` or `tokens`.
The `/api/v1/models` response reports this declaration beside the offering's prices.

Page billing uses the published `page_input` rate.
Token billing uses measured provider usage and the selected offering's token rates.
Google PDF recognition uses token billing.
An optional `input_page_estimate` states estimated input tokens, source, and assumptions.
It excludes output tokens and never sets the actual charge.

An offering needs a known billing basis and the corresponding USD rates to serve recognition.
Starport records missing, estimated, or inconsistent usage as an unknown cost.
It does not treat unknown usage as free work.

A precheck uses a minimum page charge where one is available.
That precheck does not reserve the cost of a token-billed request.
When a budget applies, the router then reserves a bound for the selected
recognition offering, by pages or by tokens, before the recognition call. It
also reserves a bound for the selected chat offering before the chat call.
A refused reservation stops the attempt before dispatch.
The [production status](PRODUCTION-STATUS.md) states the separate limits of
production budget qualification.

### What a reader sees

The usage record names the engine, page counts, elapsed time, and recognition cost.
Each `extractions` entry retains the offering, generation, call time, billing basis, measured tokens, and known cost or failure reason.
Recognition charges remain recorded when later chat or streaming fails.
Missing whole-request cost does not erase a known recognition charge.
Spend totals include known charges but cannot prove that all provider work settled.

The console at `/documents` shows each document read and the available recognition offerings.
Page-based offerings show a price per thousand pages.
Token-based offerings show input and output rates per thousand tokens.
Optional input estimates state their assumptions and exclude output.

### The extraction cache

Each gateway process keeps a bounded local extraction cache. The key is the
account, the document content hash, the engine, and the catalog generation. A
retained entry is reused for one hour. A turn that reused every attachment
reports `extraction_cached`, which separates a page an earlier turn paid for
from a page no provider ever charged for.

The entries hold text rather than bytes. Processes do not share them, so a
document that two replicas read costs two reads. An entry can expire, the cache
can evict an entry, and the cache can drop a fill, for example for a large
extraction. Each of these costs a second read and fails no turn.
`STARPORT_CACHE_ENABLED=false` or `STARPORT_CACHE_EXTRACTIONS_ENABLED=false`
turns the cache off.

## Video Jobs

A video takes minutes, so a submission answers with a job identifier rather
than with a video. The caller comes back to that identifier until the job
reaches a terminal state, and then reads the bytes this gateway stored for it.

Starport polls providers that return asynchronous job handles.
For native video inference, Starport retains one provider connection in a bounded worker.
The submission returns after Starport stores dispatch ownership.
The caller reads the gateway job while the worker waits for the result.
Native request identifiers do not permit provider polling or cancellation.
Starport returns HTTP 409 for native cancellation requests.

A native response receipt retains the result, measured duration, and asset bytes.
Recovery reads this receipt without another inference request.
The first stored receipt is immutable. An exact callback retry preserves its original timestamp.
A conflicting callback cannot replace its measured usage or content.
Recovery verifies already-stored asset bytes before attempting another download.

A lost response leaves `submission_status` as `unconfirmed` and retains required budget capacity.
Starport never automatically repeats uncertain inference.
Inline assets support durable recovery. External downloads require explicit origin grants, as described below.

### The routes and their scopes

| Route | Scope | Meaning |
| --- | --- | --- |
| `POST /v1/videos` | `videos:write` | submit one job |
| `GET /v1/videos` | `videos:write` | list the account's jobs |
| `GET /v1/videos/{video_id}` | `videos:write` | read one job |
| `GET /v1/videos/{video_id}/content` | `videos:write` | read the stored bytes |
| `POST /v1/videos/{video_id}/cancel` | `videos:write` | request cancellation |
| `POST /v1/videos/{video_id}/reconcile` | `videos:write` | explicitly check an accepted provider job |

The OpenRouter family serves the same six paths under `/api/v1/videos`.
The `reconcile` route is a Starport extension.

One scope covers the whole surface. The account that submits a job is the only
account that can read it. A separate read scope would therefore name a
capability no other caller can hold.

### The job states

A job holds one of five states:

| State | Meaning |
| --- | --- |
| `queued` | dispatch ownership exists, or the provider accepted work that has not started |
| `running` | the provider is working |
| `completed` | the video is ready, and this gateway may still hold the bytes |
| `failed` | the job ended without a usable result, and `error.message` says why |
| `cancelled` | the provider confirmed cancellation |

The last three are terminal. A terminal job never returns to `running`, so a
caller that reads one of them can stop polling.

A cancellation response can still report `queued` or `running`.
Such a response does not release the outstanding slot.
A deletion acknowledgement alone does not confirm cancellation.
If the cancellation request fails, read the existing job before another submission.
A completion that races cancellation remains `completed`.

A completed job carries `expires_at` while this gateway still holds its bytes.
The field goes once the retention window closes. That tells a caller the work
finished and the video went, without spending a request to find out.

### Administrator reconciliation

If a native response is lost, get provider usage or explicit no-charge evidence before resolving its reservation.
A timeout, estimated cost, or missing asset cannot establish a charge. This action never generates another video.

An authenticated administrator can inspect and resolve the job through these Starport routes:

| Route | Purpose |
| --- | --- |
| `GET /api/v1/admin/accounts/{account_id}/videos/{video_id}/reconciliation` | Read the original identity, pinned valuation, and audit evidence. |
| `POST /api/v1/admin/accounts/{account_id}/videos/{video_id}/reconciliation` | Record an administrator decision and retry required settlement. |

These routes require the `admin` scope and an authenticated key or console session.
An anonymous administrator scope cannot supply an audit identity. The submitting account's `videos:write` scope cannot authorize either route.

1. Read the inspection response.
2. Verify its account, job, reservation, provider, model, and catalog generation against the provider evidence.
3. Copy its `binding` into the decision request.
4. Supply a stable `decision_id`, an `evidence_reference`, and a `reason`.
5. Select `disposition: usage` with the actual `quantities` named by the pinned valuation, or select `disposition: no_charge`.

A no-charge decision carries no quantities and zero tokens. It does not invent measured output duration.
Use an evidence reference that your operators can retrieve. Do not put credentials in the evidence reference or reason.
Starport stores the authenticated actor and decision time. The caller cannot set either field.

Starport stores the immutable decision in the original job before releasing budget capacity or its outstanding slot.
Job records use Badger locally and the selected shared KV store in replicated deployments.
This required audit does not depend on the optional SQL audit trail.
The repository refuses changes to an accepted decision and refuses to delete its job record.

An exact retry from the same actor returns the accepted decision. Changed evidence returns HTTP 409 and requires explicit correction.
HTTP 503 can follow a committed decision if settlement fails. Inspect the decision before retrying the same request.
The original reservation and catalog valuation remain binding after a restart or configuration change.

Ordinary job responses expose only `reconciliation_status`:

| Value | Meaning |
| --- | --- |
| `evidence_required` | The dispatch has no confirmed response. |
| `administrator_recorded` | The audit exists, but required settlement or optional reporting remains pending. |
| `administrator_resolved` | Settlement and reporting acknowledged the administrator decision. |
| `provider_evidence_review_required` | A later provider response requires review against the immutable decision. |

The job ends as `failed` with `native_response_unavailable`. This describes the unavailable result, not a provider cancellation or free request.
Usage records distinguish `administrator_usage` and `administrator_no_charge` through `billing_disposition`.
Private evidence, reasons, and provider request identifiers remain on the administrator route.

A later provider response cannot replace the administrator decision or silently change its charge.
If that evidence cannot confirm the decision, Starport blocks new admission in the original budget windows in the same transaction that publishes the conflict.
Matching evidence preserves the accepted charge and permits normal operation. Conflicts require explicit reconciliation.
Unrelated accounts remain available. Existing evidence and charges remain unchanged.

Starport retains its billing evidence and original private response through the response's retention deadline.
The billing evidence remains after asset expiry. A conflicting decision requires explicit correction outside this endpoint.

### Retention and the polling budget

```text
STARPORT_JOBS_ASSET_RETENTION=24h
STARPORT_JOBS_MAX_ASSET_BYTES=268435456
STARPORT_JOBS_SWEEP_INTERVAL=1h
STARPORT_JOBS_MAX_WORKERS=2
STARPORT_JOBS_EXECUTION_TIMEOUT=10m
```

External video downloads require an explicit origin grant. The default denies every external download.

Set `STARPORT_JOBS_ASSET_DOWNLOAD_ORIGINS` to comma-separated HTTPS origins without paths, queries, or trailing slashes.
For example, `https://assets.example.com,https://media.example.com:8443` grants those two origins.
A provider response cannot add a grant. Configuration changes require a restart.
Literal loopback HTTP origins support local development when explicitly configured.

The download client sends no inference credentials, cookies, or referrer.
It follows no redirects and uses no environment proxy. HTTPS certificate validation remains mandatory.
Each transfer has a 30-second deadline and the submitted asset byte bound.
The submission worker limit also bounds simultaneous native asset recovery on each replica.

The `asset_status` field reports retrieval state.

| Value | Meaning |
| --- | --- |
| `pending` | Asset recovery has not finished. |
| `blocked` | The download requires an operator-approved origin. |
| `retry` | A later read or sweep can retry the failed transfer. |
| `invalid` | Content, size, or changed bytes failed validation. |
| `stored` | Starport holds the asset. |
| `expired` | The original retention window ended. |

Recovery never starts another generation request. It cannot extend the original retention window.
Asset failure does not discard measured usage or block budget settlement.

Job reads, content retrieval, cancellation, and reconciliation remain available after budget exhaustion.
Authentication and account ownership still apply. Routes that start paid work retain budget checks.

Each replica permits two simultaneous video submission workers by default.
A full worker set returns HTTP 503 before provider dispatch.
Native inference uses the configured execution deadline, including response transfer.
A timeout retains uncertain work and does not prove provider cancellation.
Shutdown cancels workers before the provider registry and storage close.

Optional usage reports use submission prices and measured duration.
Provider cost estimates and terminal states cannot establish a charge.
An explicit measured zero differs from absent usage.
The job record preserves unknown usage for required settlement.

The retention window defaults to 24 hours.
Native jobs measure it from the stored response receipt.
Provider-polled jobs measure it from their first durable asset preparation.
Native recovery retains the submission asset bound and retention window.

Provider-polled jobs retain their prepared identity, digest, measured size, and expiry before writing bytes.
A lost write acknowledgment leaves that preparation available for refresh or startup recovery.
The job reports `asset_status: "pending"` until Starport verifies the stored bytes.

All video receipts and assets use immutable publication in `retained-v1`.
Expiry confirms backend retirement before marking cleanup complete.
Delayed writers cannot recreate retired content. Backups must preserve retirement markers.
Job schema 5 requires coordinated migration.
Native platform, storage-readiness, staging-cleanup, and restore qualification remain open.

A generated video is an answer a caller collects.
Provider retention does not change the gateway retention window.
A caller that comes back past the window reads HTTP 410 and the window length
in the refusal.

One stored asset defaults to a 256 MiB bound. Content reads stop at expiry.
Cleanup replaces the live object with a retirement marker. Existing filesystem readers can finish.

On versioned object stores, noncurrent payload versions and incomplete uploads require backend cleanup.
Preserve current retirement markers when configuring that cleanup.
The gateway retention window does not set a physical deletion deadline for backups or object versions.

For asynchronous provider jobs, a single-job GET can check the provider during the first hour after submission.
After that window, GET retains the last provider state and returns `polling_status: "paused"`.
A listing reads stored records without provider calls.
A local timeout does not prove that provider work stopped.
The outstanding slot remains held until the provider confirms a terminal state.
A timeout does not prove a zero charge or permit a reservation refund.

Select **Check provider** in the Jobs page, or call the `reconcile` route.
This action uses current caller authorization and provider access to check the existing provider handle.
The operation has a 30-second timeout. It never submits generation or restarts automatic polling.

A provider error retains the job and its capacity claim. Retry the check when provider access returns.
An unconfirmed submission has no trusted provider handle and refuses this action.

The sweep reports `awaiting_reconciliation` for accepted jobs beyond the polling window.
This count describes records observed during that pass. It is not a count of new failures.
Provider completion and billing settlement remain separate facts.

Video bytes go to the same backend that `## File Storage` above configures. A
deployment that sets `STARPORT_FILES_BACKEND=objectstore` serves a video from
any node. One that leaves the filesystem default serves it from the node that
stored it.

### Bounding what an account holds open

Set `outstanding_jobs` on the account limits or on a gateway API key, and the
tighter of the two applies. It defaults to eight. The gateway answers an
account at its bound with HTTP 429 and a `rate_limit_error`, and the caller
waits for one of its own jobs to finish.

An outstanding job bound is a level and not a rate. A submission raises it, a
terminal state lowers it, and no interval resets it. It bounds concurrent
provider work rather than request volume. It therefore composes with the
request and token rates rather than replaces them.

## Guardrails

A guardrail check reads canonical text and answers allow, redact, or refuse.
Checks run in the configured order over the request before planning and over
the answer before the caller reads it. Guardrails stay off until configuration
names a check, and an unconfigured deployment pays nothing on the request
path.

A configured check that cannot evaluate refuses rather than waves the text
through unread. A refusal answers HTTP 400 with the check name, and the usage
record carries the verdict. On a stream the gateway holds answer text in a
bounded window and inspects each window before release.

```bash
export STARPORT_GUARDRAILS_CHECKS="pii,moderation"
```

An unknown check name refuses to start.

### The pii check

The `pii` check detects personal identifiers with no model call: email
addresses, phone numbers, card numbers under Luhn, and dashed US SSNs. The
`redact` mode rewrites each identifier to a bracketed label such as
`[redacted-card]`. The `refuse` mode stops the exchange, and the reason names
the categories rather than the values.

```bash
export STARPORT_GUARDRAILS_CHECKS="pii"
export STARPORT_GUARDRAILS_PII_MODE="redact"
```

The mode defaults to `redact`.

### The moderation check

The `moderation` check classifies text with a catalog moderation model and
refuses when any category scores at or above its threshold. The call rides
the account's own routing. Credential selection, usage capture, and limits
treat it as the account's own moderation request. The classification draws
its own usage record beside the turn that asked for it.

```bash
export STARPORT_GUARDRAILS_CHECKS="moderation"
export STARPORT_GUARDRAILS_MODERATION_MODEL="openai/omni-moderation-latest"
export STARPORT_GUARDRAILS_MODERATION_THRESHOLD="0.5"
export STARPORT_GUARDRAILS_MODERATION_THRESHOLDS="violence=0.8,self-harm=0.2"
```

The default threshold is `0.5`. A category named in the override list reads
its own threshold, and every other category reads the default. A pipeline
that names the moderation check without a model refuses to start.

## Semantic Cache

The exact response cache answers only an exact repeat of a request. The
semantic cache adds a similarity index beside it, so a close paraphrase
of a cached prompt can answer from the cache. The layer never stores a
response of its own. It holds vectors that point at exact cache entries,
and the index drops a vector whose entry expires.

A similarity match stays inside one similarity scope. The scope pins the
account, the catalog generation, the model, the sampling parameters, the
tools, and the routing policy. Only the prompt text may differ. A paraphrase
therefore never crosses a boundary that the exact cache keeps apart.

The layer is off by default and needs two opt-ins:

```bash
export STARPORT_SEMANTIC_CACHE_ENABLED="true"
export STARPORT_SEMANTIC_CACHE_MODEL="openai/text-embedding-3-small"
```

The deployment flag alone answers nothing. Each request also opts in with
the `X-Semantic-Cache: true` header, and only a request the exact cache
would store is eligible. The embedding call rides the account's own routing
through the gateway's embeddings path. It draws its own usage record beside
the turn that asked for it. Enabling the layer without an embedding model
refuses to start.

Two optional bounds tune the index:

```bash
export STARPORT_SEMANTIC_CACHE_THRESHOLD="0.95"
export STARPORT_SEMANTIC_CACHE_MAX_ENTRIES="128"
```

The threshold is the minimum cosine similarity that answers, and it must sit
in `(0, 1]`. The entry bound caps the vectors one similarity scope holds,
and the oldest vector leaves first. The values above are the defaults.

A similarity answer reports `X-Cache: HIT` with `X-Cache-Age`, the same
vocabulary an exact hit uses. It adds `X-Cache-Similarity` with the cosine
score, so a caller can tell the two apart. An embedding or index failure
never blocks the request. The gateway logs the failure and pays the
provider it would have paid anyway.

## Preset Revisions

Every preset save is an immutable revision with an incrementing number.
The first save is revision 1, and each update or rollback adds one. An
edit therefore never destroys the configuration a running client depends
on. The revision number is also the optimistic-concurrency token an
update names, so the two meanings never diverge.

A request selects the latest revision with `@preset/name`, in the model
field or the OpenRouter `preset` body field. A request pins one stored
revision with `@preset/name@N`. A pin to a revision that does not exist
fails like an unknown preset.

The history routes sit beside the preset routes:

```bash
curl "$STARPORT_URL/api/v1/presets/fast/history" \
  -H "Authorization: Bearer $STARPORT_API_KEY"

curl -X POST "$STARPORT_URL/api/v1/presets/fast/rollback" \
  -H "Authorization: Bearer $STARPORT_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"to_revision": 1, "revision": 3}'
```

The history answers stored revisions newest first, and any authenticated
key reads it. A rollback needs the `presets:write` scope. It saves a new
head revision that copies what `to_revision` stored. The `revision` field
names the head the caller read, so a concurrent save answers `409` instead
of a silent overwrite.

Deleting a preset drops its history. The console renders the history
behind each preset row, with a restore action per old revision.

## Container Start

The default Compose file starts one Starport process with Badger, SQLite, and
local file storage. Its optional `.env` file passes catalog-declared provider
values into the container. Copy the example and set the master key and provider
values that this deployment needs. This example uses OpenAI:

```bash
cp .env.example .env
chmod 600 .env
# Edit .env. Set STARPORT_SECURITY_MASTER_KEY and OPENAI_API_KEY.
docker compose build starport
docker compose run --rm starport auth bootstrap --name primary-admin
docker compose run --rm starport auth rotate
docker compose up -d starport
```

Save the gateway key from the bootstrap. Do not bootstrap the same identity
repository again. Rotation prepares the local admin token for the container's
network bind. Keep its printed value private.

The host publishes the API on `127.0.0.1:7827`. Set `STARPORT_PORT` to change the
host port. Add an authenticated TLS ingress before exposing the service remotely.
The container binds `0.0.0.0` inside its own network namespace.

The image selects four explicit roots. These defaults apply when an operator
has not supplied a path override:

| Volume | Container path | State |
| --- | --- | --- |
| `starport-config` | `/var/lib/starport/config` | Primary configuration at `starport/config.env`. |
| `starport-data` | `/var/lib/starport/data` | Badger at `badger/`, SQLite at `sqlite/starport.db`, file bytes at `files/`, local admin token, and catalog baseline at `catalog/baseline/`. |
| `starport-state` | `/var/lib/starport/state` | Catalog runtime at `catalog/runtime/default/` and credential state. |
| tmpfs | `/var/lib/starport/cache` | Reconstructible cache data. A restart clears it. |

The container has a read-only root file system, and `/tmp` uses tmpfs. A
deployment that writes outside the declared mounts stops at start. Move a
path override inside one of the three volumes.

Run `docker compose run --rm starport config paths --json` to inspect the
selected paths. Badger uses synchronous writes in this recipe.
Back up all three named volumes and the master key. Container replacement
preserves the volumes. `docker compose down --volumes` deletes them.

This recipe requires fresh storage. Earlier Compose versions used Valkey for KV
records and different local path defaults. Changing the storage mode does not
migrate those records. Retain the prior configuration and volumes until the operator verifies an
explicit migration. This guide does not yet describe how to migrate them.

Do not scale the local recipe to multiple processes. The separate
[fleet recipe](FLEET_INITIALIZATION.md#container-recipe) requires shared Valkey,
PostgreSQL, and object storage. See [production status](PRODUCTION-STATUS.md)
for its remaining recovery and qualification limits.

## Limits and Shutdown

The main HTTP controls are:

- `STARPORT_SERVER_REQUEST_TIMEOUT`
- `STARPORT_SERVER_MAX_REQUEST_SIZE`
- `STARPORT_SERVER_MAX_HEADER_BYTES`
- `STARPORT_SERVER_SHUTDOWN_TIMEOUT`

`STARPORT_SERVER_MAX_REQUEST_SIZE` defaults to 33554432 bytes, which is 32
MiB. A caller attaches an image, an audio file, or a document as base64 inside
the JSON body, and base64 grows a payload by a third. The default therefore
holds one file of about 25 MB, which is the largest single file the provider
APIs commonly accept. Raise it if your callers send larger files.
The gateway holds the body in memory while it reads it.
`POST /v1/files` is exempt from this limit. `STARPORT_FILES_MAX_UPLOAD_BYTES`
bounds an upload body instead.

The gateway answers a body above the limit with HTTP 413. The message states
the limit in bytes. It also states the received size when the caller sends a
`Content-Length` header. The gateway refuses a caller that states no length
while it reads the body, so that message states the limit alone.

`SIGINT` and `SIGTERM` start graceful shutdown. Starport drains HTTP first.
It then closes background work, cache, providers, and storage in reverse
construction order.

## Prometheus Metrics

Starport serves a Prometheus scrape at `GET /metrics`. The scrape is on by
default and needs no credentials, the same way the health checks do. Set
`STARPORT_TELEMETRY_METRICS` to change that:

- `on` (default): serve the scrape without credentials.
- `admin`: serve the scrape only to a gateway key with the `admin` scope.
- `off`: remove the route.

Point a Prometheus scrape job at the gateway:

```yaml
scrape_configs:
  - job_name: starport
    static_configs:
      - targets: ["127.0.0.1:7827"]
```

For `admin` mode, add the gateway key as a bearer credential:

```yaml
    authorization:
      type: Bearer
      credentials: <admin gateway key>
```

The metric names carry the `starport_` prefix. The gateway counts requests,
tokens, cost, latency, time to first token, gateway overhead, cache hits,
provider failures, and budget refusals. Labels name the protocol, operation,
provider, model, and outcome. Labels never carry an account, a key, or any
other caller identity. The scrape stays safe to share with a metrics system,
and its label cardinality stays bounded.

A budget refusal writes no usage record. The refusal counter
`starport_budget_refusals_total` therefore counts refusals at the preflight
budget check itself, labeled by scope (`account`, `key`, or `team`) and
dimension (`spend` or `token`). It does not count a refusal of the router
reservation for a selected attempt.

## Distributed Traces

Starport exports OpenTelemetry traces over OTLP HTTP. Tracing is off until
you set the standard OpenTelemetry endpoint variable:

```bash
export OTEL_EXPORTER_OTLP_ENDPOINT="http://127.0.0.1:4318"
```

The more specific `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` wins when you set
both. These two names are the cross-vendor OpenTelemetry contract, so they
carry no `STARPORT_` prefix. With neither set, the tracer is a no-op and
the gateway dials nothing.

One chat request produces four spans:

- `starport.request`: the full HTTP request.
- `starport.route_plan`: the deterministic route computation.
- `starport.attempt`: one execution attempt, numbered from 1.
- `starport.provider_call`: the upstream provider call inside the attempt.

The provider-call span names the provider and the model. The request span
carries the gateway overhead and the time to first token as
`starport.overhead_ms` and `starport.ttft_ms`. Inbound W3C `traceparent`
headers continue the caller's trace, so a gateway span joins the trace your
client already started.

Span attributes never carry an account, a key, or prompt content. The same
privacy rule that bounds the metric labels bounds the spans.

## Usage Export

Usage records feed the activity API and die with retention. An analytics
system that wants its own copy has two paths: a streaming sink and an
export endpoint.

Set `STARPORT_TELEMETRY_USAGE_EXPORT` to stream each finalized record out:

- An `http://` or `https://` value posts NDJSON batches to that URL.
- Any other value is a file path that NDJSON lines append to.
- Empty (the default) exports nothing.

The sink buffers and flushes every five seconds and at shutdown. It never
blocks a request: when the target stays unreachable or the buffer fills,
records drop and `starport_usage_export_dropped_total` counts them on the
scrape. A failed post retries three times before its batch drops. The
durable store keeps every record either way. A drop only leaves a gap in
the streamed copy.

`GET /api/v1/activity/export` streams the stored records for the
authenticated key under the `activity:read` scope. It takes the same
filters the activity listing takes (`model`, `provider`, `status`,
`request_id`, `guardrail`, `since`, `until`) and serves NDJSON by default or
CSV with `format=csv`:

```bash
curl -H "Authorization: Bearer $STARPORT_API_KEY" \
  "http://127.0.0.1:7827/api/v1/activity/export?format=csv" > activity.csv
```

`GET /api/v1/admin/activity/export` streams the records of every key under
the `admin` or `admin:read` scope. A `key_id` filter narrows it to one key. The `guardrail`
filter on both routes takes `refuse` or `redact` and keeps only the turns a
guardrail closed with that verdict. Each row carries the cache fields
(`cache_status`, `cache_semantic`, `cache_similarity`) and the guardrail
fields (`guardrail_verdict`, `guardrail_check`) after the cost columns. The
console usage page downloads the same file under its active filters with the
Export NDJSON and Export CSV controls.

## Audit Log

Every admin mutation leaves one durable record: who asked, what it touched,
and whether the store accepted it. The trail covers gateway API keys,
accounts, account templates, teams, memberships, grants, shared credentials,
BYOK, presets, and the authentication mode. A record never holds a credential
value.

Each record names its actor with one prefixed string:

- `key:<name>` is a gateway API key, by name when it has one and by ID
  otherwise.
- `console:<grant>` is a machine-local console session: `ticket` or
  `local-token`.
- `user:<subject>` is an identity-grant console session.
- `anonymous` is a caller without an authenticated identity.

The outcome is `ok` when the store accepted the mutation and `error` when the
store refused it. A request refused before the store, such as a validation
failure, records nothing.

Each record carries the `request_id` of the gateway request that made the
mutation. Pass it to the activity listing as `request_id` to reach the usage
row for the same request. A write without a request context leaves the field
empty.

Each record also carries `source_ip` and `user_agent`. `source_ip` is the
TCP peer address of the request. The gateway does not read
`X-Forwarded-For` or `X-Real-IP`, because a client can set them. Behind a
reverse proxy or a load balancer, `source_ip` is the address of the proxy.
Use the proxy's own access log, joined by time and `request_id`, to find the
client behind it. The gateway stores at most 512 bytes of the User-Agent.

Read the trail with `GET /api/v1/admin/audit` under the `admin` or
`admin:read` scope. The listing serves the newest records first and takes
`action`, `actor`, `since`, `until`, `limit`, and `cursor` filters:

```bash
curl -H "Authorization: Bearer $STARPORT_API_KEY" \
  "http://127.0.0.1:7827/api/v1/admin/audit?action=key.create&limit=50"
```

The console renders the same trail on its Audit Log page. The page also
shows the chain status and has an Export NDJSON button.

A failed audit write lands in the log and never changes the caller's
response, because the mutation already happened.

### Tamper-evident chain

The trail is tamper-evident. It is not tamper-proof. Each record has a
position `seq`, the hash of the record before it in `prev_hash`, and its own
`hash`. The hash is the hex SHA-256 of a versioned, length-prefixed encoding
of the tag `starport.audit.v1`, `seq`, `prev_hash`, the time, the actor, the
action, the subject, the outcome, the `request_id`, `source_ip`, and
`user_agent`. `chain_version` names the encoding, and it is `1`.

All replicas append to one chain. Each append locks one head row in the
same transaction as the insert, on SQLite, PostgreSQL, and MySQL. A
verification finds these changes made directly in the database:

- An edited field in a record.
- A deleted record, including the newest one.
- Two records that changed position.
- A record inserted without a chain position.

A database owner can rewrite every record and every hash, and the result
verifies. The chain alone does not stop this. Send the hashes off the host
(see the webhook below), so that a rewrite disagrees with a copy the
database owner cannot change.

### Verify the chain

Run the command on a host that reads the same relational store:

```bash
starport audit verify
starport audit verify --json
```

The command runs no migration and writes nothing, so it is safe beside a
running gateway. It prints the result and exits with code 0 when the chain
verifies. When the chain is broken, it prints the first broken `seq` and the
reason, and exits with code 1.

The same check is available under the `admin` or `admin:read` scope:

```bash
curl -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
  http://127.0.0.1:7827/api/v1/admin/audit/verify
```

```json
{"ok": false, "checked": 19, "first_seq": 12, "last_seq": 30, "broken_seq": 30, "reason": "hash does not match the record content", "anchor": {"seq": 11, "hash": "…", "row_count": 11, "reason": "prune", "recorded_at": "2026-11-30T09:00:00Z"}}
```

The route answers `200` for a broken chain too. Read `ok`. The walk stops
at the first break, so `checked` and `last_seq` include the broken record.

### Retention and anchors

`STARPORT_AUDIT_RETENTION` sets the window, and the default `9600h` keeps 400
days. After an audit write, each gateway prunes at most once an hour. A
prune removes only the oldest records, as one run of `seq` values that
starts at the oldest record. In the same transaction, it writes an anchor
with the `seq` and the hash of the last record it removed. Verification
starts after the newest anchor. Because a prune removes only that run, a
record older than the window stays until every record before it is also
older than the window.

### Export the trail

`GET /api/v1/admin/audit/export` streams the chained records as NDJSON,
oldest first, under the `admin` or `admin:read` scope. Each line holds
`seq`, `prev_hash`, `hash`, and `chain_version` with the record. `from`
(inclusive) and `to` (exclusive) take RFC 3339 times. The export holds every
record from the first `seq` in the window to the last one. Record times can
be out of `seq` order, so a record from outside the window can appear
between them:

```bash
curl -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
  "http://127.0.0.1:7827/api/v1/admin/audit/export?from=2026-11-01T00:00:00Z" \
  > audit.ndjson
```

An export is one run of the chain, so it verifies without the gateway. The
first record's `prev_hash` starts the walk. Each next record must link to
the one before it and recompute to its `hash`.

### Send the hashes off the host

With a webhook receiver configured, the gateway emits one `audit.recorded`
event for each record after its transaction commits. The event `data`
holds the record fields with `seq`, `prev_hash`, `hash`, and
`chain_version`. Store these events where the database owner cannot write.
To find a rewrite, compare the stored hashes with an export or a verify.

Delivery never blocks an audit write. A full queue drops an event. An
event that fails every delivery attempt is also dropped. Both count in
`starport_webhook_dead_letters_total`. A receiver finds a dropped event as a
gap in `seq` and fills it from the export route.

### Upgrade to the chain

Migration `0014_audit_chain` adds the chain columns and tables. Records
written before it keep their fields and take `seq` 0. At the first start
after the migration, the gateway chains them once, in their original order.
It then records an `adopt` anchor with their count. After that, a record
with `seq` 0 is a verification failure.

Upgrade every replica together. A replica that runs an older binary writes
records without a chain position, and it prunes without an anchor. Both
show as a broken chain.

## Webhooks

Starport pushes gateway events to HTTP endpoints you name. Webhooks stay
off until configuration names a receiver.

Set two environment variables:

- `STARPORT_EVENTS_WEBHOOK_URLS` holds the receiver URLs, comma separated.
- `STARPORT_EVENTS_WEBHOOK_SECRET` holds the signing secret.

The gateway emits eight event types:

- `budget.exhausted` when a budget refusal writes a 402 answer.
- `job.completed`, `job.failed`, and `job.cancelled` when an asynchronous
  job reaches its terminal state, once per job.
- `provider.health.changed` when a provider's status page moves to a new
  indicator.
- `key.created` and `key.deleted` when an admin mutation lands.
- `audit.recorded` when an audit record commits, with its chain hashes.

Every delivery is one JSON envelope:

```json
{
  "id": "evt-sample",
  "type": "budget.exhausted",
  "time": "2026-08-30T00:00:00Z",
  "data": {"scope": "account"}
}
```

The `data` map carries identifiers, scopes, and states only. An
`audit.recorded` payload also carries the audit record, with its source
address and User-Agent. A payload never holds a provider credential, a
gateway key token, or prompt or response content.

Each POST carries an `X-Starport-Signature` header: `sha256=` followed by
the hex HMAC-SHA256 of the raw request body under your secret. Verify it
before you trust a delivery. With the secret `whsec_demo_secret` and the
body

```json
{"id":"evt-sample","type":"budget.exhausted","time":"2026-08-30T00:00:00Z","data":{"scope":"account"}}
```

the header value is
`sha256=45f5f4544c3390994afa396a4fe0415d0c9574a32a3e1973bd9342b3e02a5b1d`.
Compute the same HMAC over the received bytes and compare with a
constant-time equality check.

Delivery is asynchronous and never blocks a request. Each event gets three
attempts per endpoint with doubling backoff, and a queue of at most 1000
undelivered events. An event that spends every attempt, or arrives at a
full queue, drops and counts on the scrape as
`starport_webhook_dead_letters_total`. At shutdown the dispatcher delivers
what is already queued before it stops.

Read the same state without a scrape:

```bash
curl -H "Authorization: Bearer $STARPORT_ADMIN_KEY" \
  http://127.0.0.1:7827/api/v1/admin/webhooks
```

The answer names each receiver with its credential and query string
removed. It lists the event types the gateway emits. It states the
undelivered queue depth against its capacity, and the dead letter count
since the process started:

```json
{
  "configured": true,
  "endpoints": ["https://hooks.example.com/starport"],
  "events": ["budget.exhausted", "job.completed", "job.failed", "job.cancelled", "provider.health.changed", "key.created", "key.deleted", "audit.recorded"],
  "queue": {"depth": 0, "capacity": 1000},
  "dead_letters": 0
}
```

A deployment with no receiver answers `configured: false` with an empty
endpoint list and the same event list. The console Settings page reads
this route.

## Failure Diagnosis

Run `starport doctor --probe` before you start the server. The output names
each failed check and keeps all secret values redacted.

- `provider credential master key is required`: set
  `STARPORT_SECURITY_MASTER_KEY`. On an empty local root, `starport dev` or
  `starport serve` creates the master key. See
  [Initialize Persistent State](#initialize-persistent-state).
- `starport setup state is incomplete`: inspect the named configuration file,
  then run the named recovery command.
- `a gateway API key is required; run "starport auth bootstrap --name <name>"`:
  create the first named identity in configured storage. On an empty local
  root, `starport dev` or `starport serve` creates it.
- Provider credential state is `not_configured`: set one of the conventional,
  derived, cloud, or secret-reference values that its Starmap profile declares.
- HTTP 401: the bearer value does not match an active stored identity.
- HTTP 403: the identity lacks the required scope or owns a different key.
- No route candidate: the model, provider policy, account policy, capability,
  context limit, or current offering availability rejected every route.
- SDK check is `UNVERIFIED`: install the named optional official SDK before
  treating that client as tested.

Starport emits structured JSON logs by default. Each request includes a
request ID. Do not log raw gateway keys, provider keys, or master keys.

Starport trusts only the direct TCP peer for client-IP logs. It ignores
`X-Forwarded-For` and `X-Real-IP`. A future trusted-proxy configuration must
name the proxy header and trust boundary explicitly.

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

The verifier must exit 0 and report `Summary: 11 passed, 0 failed`. Required raw HTTP
smoke checks must pass. Optional SDK checks can be green or `UNVERIFIED`. Do
not report an unverified SDK as compatible.

### Correct an administrator billing decision

Use a correction when new evidence changes an accepted decision. The first decision and independent provider evidence remain immutable.
Corrections never submit another generation. They use the original reservation, budget windows, and pinned prices.

| Route | Purpose |
| --- | --- |
| `POST /api/v1/admin/accounts/{account_id}/videos/{video_id}/reconciliation/corrections` | Retain a new decision and apply it to the inspected job. |
| `GET /api/v1/admin/accounts/{account_id}/videos/{video_id}/reconciliation/corrections/{decision_id}` | Inspect one retained intent, application result, and optional report result. |

Both routes require authenticated administrator access. Account inference scopes cannot authorize them.

New corrections must commit within 90 days after the original settlement.
A correction never extends this deadline. Exact accepted retries remain idempotent after the deadline.
Unresolved reservations and accepted audit evidence never expire through retention cleanup.

Required reservations use their storage authority's original settlement time.
Jobs without required reservations use the original administrator decision time.
After expiry, inspection reports `correction_horizon_expired`, and a new correction returns HTTP 409.

1. Read the original reconciliation inspection route.
2. Review the first decision, late provider evidence, latest correction, and pinned valuation.
3. Copy `correction_binding` into the new request's `binding`.
4. Supply a new stable `decision_id`, actual quantities or explicit no-charge evidence, an evidence reference, and a reason.
5. Submit the request to the corrections route.
6. Inspect the result before retrying after an unavailable response.

The request uses the same fields as the first reconciliation.

The service supplies the authenticated actor and decision time.
An empty `correction_binding` with `correction_unavailable_reason` means required settlement cannot currently support inspection.

Starport retains intent before changing a charge. It then commits the job, audit outcome, required charge, and dispute resolution in one transaction.
A pending intent does not change effective billing. New evidence invalidates its inspected state and requires a new decision.
A new intent can supersede a pending intent while preserving both. It cannot erase an applied decision.

An exact retry from the same actor returns retained state.

Changed content under the same identifier returns HTTP 409.
An older exact retry never reverses a newer correction. HTTP 503 can follow a committed transaction, so inspect before retrying.

The inspection includes `applied_correction_id`, `reported_correction_id`, and the latest correction audit.
Each intent links to its previous intent and previous applied decision. Use the correction inspection route to follow that history.

| Status | Meaning |
| --- | --- |
| `correction_pending` | Durable intent awaits required settlement. |
| `correction_review_required` | Evidence changed after the operator inspected it. |
| `correction_reporting_pending` | Required settlement completed, but optional usage reporting has not acknowledged the correction. |

Optional reports retry in applied-decision order. A report failure does not prevent a new required budget decision.
Activity and exports preserve original billing fields alongside corrected values. Corrections do not add another request count.
Report outcomes are `delivered`, `expired`, or `disabled`. Expired reports cannot recreate usage outside its original retention deadline.

Required audit history remains in the selected KV store after optional usage expires. Missing audit records prevent further correction.
If original reporting expires before delivery, inspection records `reporting_expired_at` and leaves `accounted` false.
Recovery stops retrying that original report. Required settlement and later corrections remain independent.

Job payload schema 6 and correction history schema 1 require the matching migration contract.
The production qualification plan still owns populated migration and full fleet recovery evidence.
