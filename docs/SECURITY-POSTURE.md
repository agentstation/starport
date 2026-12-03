# Starport Security Posture

Last updated: 2026-12-01

This document answers the questions a security review asks. It covers
credential storage, encryption at rest, authentication, the audit
record, and what leaves the process. Each claim names the test or the
verification gate that proves it. The gates live in `scripts/` and run
in CI.

This document describes the deployed posture. Vulnerability disclosure
lives in [SECURITY.md](../SECURITY.md). The operational procedures live
in the [operator guide](OPERATOR-GUIDE.md).

## Credential model

Starport separates three credential ideas. A gateway API key
authenticates a caller. A provider credential pays a provider. A local
admin token admits the operator's own browser. The
`verify-auth-onboarding.sh` gate holds the separation across 26
conditions. One of them makes sure that no controller derives a credential
scope from an API key ID.

### Gateway API keys

- Starport mints a key once with the `STARPORT` prefix and 42
  characters of Crockford base32 entropy from `crypto/rand`
  (`internal/apikey/issuer.go`).
- Starport stores only the SHA-256 hash of the secret. The plaintext
  appears once, in the response that answers the mint request.
  Evidence: `TestIssuerStoresOnlyCredentialHash` in `internal/apikey`.
- Authentication re-hashes the presented bearer and looks the hash up.
  Query-string credentials are not accepted. Evidence:
  `TestAuthMiddleware_RequireAPIKey` and `TestExtractAPIKey` in
  `internal/server`.

### Provider credentials

- Operator and account credentials rest under AES-256-GCM. The
  per-record key derives from the master key with Argon2id over a
  random 32-byte salt (`internal/credentials/encryption.go`).
  Evidence: `TestEncryptionService_EncryptDecrypt` and
  `TestArgon2Parameters` in `internal/credentials`, and
  `TestEncryptionTampering` in `internal/providers/keyring`.
- The master key comes from `STARPORT_SECURITY_MASTER_KEY`. Startup
  refuses a key shorter than 32 bytes. Evidence:
  `TestSecurityConfig_Validate` in `internal/config` and
  `TestNewEncryptionService_InvalidKey` in `internal/credentials`.
- Startup refuses a gateway with no master key. Evidence:
  `TestProductionCompositionFailsClosed` in `internal/app`. The one
  exception is the first run of a loopback gateway with local
  management on the default local paths. That run generates a key.
  Evidence: `TestFirstRunQualifiesOnlyALoopbackLocalPlatformRoot` in
  `internal/setup`.
- First-run setup writes the key to a mode `0600` config file in a
  mode `0700` directory (`internal/setup`).
- No API response returns a stored provider secret. Evidence:
  `TestACredentialResponseNeverCarriesItsSecret` in
  `internal/server/controllers` and `TestKeyLeakage` in
  `internal/providers/keyring`.
- A credential can instead reference an external secret manager.
  Supported: HashiCorp Vault, OpenBao, AWS Secrets Manager, Azure Key
  Vault, and GCP Secret Manager. Starport then stores the reference,
  not the material. The gateway process keeps the resolved material in
  memory between refreshes.
  Evidence: the `internal/credentials` secret-source tests,
  including `TestDirectSecretSourceErrorsDoNotExposeReferences`.

### Local admin token

- The token uses the `starport_local_` prefix, so it cannot be mistaken
  for a gateway key. It rests in one file at mode `0600`. Evidence:
  `TestTokenIsNotMistakableForAGatewayKey` and
  `TestTokenFileIsOwnerOnly` in `internal/localauth`.
- Comparison is constant time through `subtle.ConstantTimeCompare`.
  Starport refuses an unrotated token from off the machine. Evidence:
  `TestAuthorizesMatchesExactly` and
  `TestAnUnrotatedTokenIsRefusedFromOffMachine`.

## Encryption at rest

| Data | Store | At rest |
| --- | --- | --- |
| Provider credentials | KV store (`credentials:v1:`) | AES-256-GCM, Argon2id-derived key |
| Gateway API keys | KV store (`identity:v1:`) | SHA-256 hash only |
| Local admin token | one owner-only file | plaintext at mode `0600` |
| Accounts | KV store (`account:v1:`) | plain records that never hold a credential value |
| Users, teams, grants, audit log | relational store | plain rows that never hold a credential value |

The relational store defaults to embedded SQLite, and one contract
suite holds the Postgres and MySQL peers. Evidence:
`TestDialectMigrationSetsAgree` in `internal/sqlstore` and the
`verify-credential-sharing.sh` gate.

## Authentication modes

- Starport requires authentication by default.
  `STARPORT_SECURITY_AUTH_MODE` and the console can disable it, and
  the server reads the policy per request.
  Evidence: `TestAuthModeDefaultsToRequired` and
  `TestPolicyIsReadPerRequest`.
- The exposure tripwire refuses disabled authentication on a
  non-loopback bind unless the operator sets
  `STARPORT_SECURITY_ALLOW_REMOTE_NO_AUTH=true`. Evidence:
  `TestAuthenticationExposureTripwire` in `internal/config`.
- Disabled authentication meters an anonymous key whose scopes never
  include `admin` or `admin:read`. Evidence:
  `TestAnonymousScopesExcludeAdmin`, `TestAnonymousHoldsNoAdminScope`,
  `TestDisabledAuthenticationKeepsTheAdminPlaneClosed`, and
  `TestDisabledAuthenticationKeepsTheAdminReadPlaneClosed`.
- Admin access is a scope on a gateway key, not a separate credential.
  The `admin` scope reads and changes the admin plane. The `admin:read`
  scope reads the admin plane and changes nothing. The
  `RequireAdminRead` middleware guards the admin route group. It admits
  `admin:read` for `GET` and `HEAD` only, and it admits `admin` for
  every method. A route whose read must stay closed to an auditor keeps
  the `RequireAdmin` middleware, which admits only `admin`. Account
  access needs the caller's own account or `admin`. Evidence:
  `TestAuditorReadsTheAdminPlaneAndChangesNothing` walks every admin
  route against a named list of auditor reads, so a new admin read
  fails the test until it is named. `TestAuditorReachesNoCredentialPlane`
  keeps the shared provider credentials closed to an auditor.
- Console sessions are HMAC-SHA256 signed cookies with a 12 hour TTL,
  `HttpOnly`, and `SameSite=Lax`. The gateway reads the local token at
  startup. After `starport auth rotate`, restart the gateway. The
  restarted gateway refuses every earlier session and launch ticket.
  Evidence:
  `TestRotatingTheTokenInvalidatesEverySession` and
  `TestSessionCookiesKeepTheSecretAwayFromScripts`.
- The `verify-console-session-grants.sh` gate holds the session grants
  across 16 conditions, including the constant-time compare and the
  exposure rule.

### SSO and identity

- Google and GitHub OAuth sign-in run through goth. Enterprise SSO runs
  through WorkOS. Both are off until configured under
  `STARPORT_IDENTITY_`, and startup refuses a half-configured
  provider. Evidence: `TestOAuthSignInEndToEnd`, `TestWorkOSSSOEndToEnd`,
  and `TestAnUnconfiguredGatewayRefusesIdentitySignIn`.
- A generic OpenID Connect issuer runs through `github.com/coreos/go-oidc/v3`
  and `golang.org/x/oauth2`, not through goth. It uses the authorization code
  flow with PKCE (S256), a state value in an HttpOnly cookie, and a nonce.
  Starport verifies the ID token signature against the issuer JWKS, and the
  issuer, audience, expiry, and nonce. A state or nonce compare is constant
  time. Evidence: `TestOIDCEndToEnd`, `TestOIDCRefusesAnUntrustedIDToken`,
  and `TestOIDCRefusesAStateMismatch` in `internal/identity`.
- OpenID Connect discovery runs in the background with a bounded timeout. A
  failed discovery makes the provider unavailable and does not stop the
  gateway. The client secret can be a secret reference, read when the
  provider becomes ready. Evidence: `TestOIDCDiscoveryTimeoutDoesNotBlockStartup`,
  `TestOIDCClientSecretSource`, `TestOIDCConfigValidation`,
  `TestIdentityAcquisitionBindsTheSecretReference`, and
  `TestResolveReferenceReadsASecretManager`.
- An identity session reaches only the accounts its grants name.
  Evidence: `TestReachableAccountsFoldGrants` in `internal/identity`.

### Roles

- Each identity user has one role: `member` (the default), `auditor`,
  or `admin`. `authorization.RoleScopes` is the one rule from role to
  scopes. A member holds the account scopes. An auditor adds
  `admin:read`. An admin adds `admin`, the superset. A value that is not
  a role gets the member scopes. Evidence: `TestRoleScopes` in
  `internal/authorization`.
- A console session takes its scopes from the role of its user, and
  from nothing else. Evidence: `TestSessionScopesFollowTheRole` and
  `TestIdentitySessionAdminPlaneFollowsTheRole`.
- A role change withdraws the cached authorization of the user. An open
  session gets the new role on its next request. Evidence:
  `TestSessionRoleDemotionReachesTheLiveSession`.
- The operator maps identity-provider groups and verified emails to
  roles with the `STARPORT_IDENTITY_ROLES_*` settings. The groups come
  from WorkOS or from the configured OpenID Connect groups claim. An
  unverified email never matches. Starport stores an OpenID Connect email
  only when `email_verified` is the boolean `true`. Evidence for OpenID Connect:
  `TestOIDCGroupsMapToRoles` and `TestOIDCUnverifiedEmailDoesNotMap`. A role that the mapping set returns to `member`
  at the next authentication that no longer matches, and the console
  cannot change it. Evidence: `TestRoleMappingResolve`,
  `TestUnverifiedEmailNeverMaps`, `TestMappingAppliesAtAuthentication`,
  `TestARacedArrivalStillDemotes`, and
  `TestAssignRoleRefusesAMappedRole` in `internal/identity`.
- Only `admin` changes a role, through the console or
  `PUT /api/v1/admin/users/{user_id}/role`. Evidence:
  `TestSettingAUserRoleThroughTheAdminSurface`.
- The local admin token and the launch ticket do not use roles. Their
  sessions run as the local operator of the machine, with every scope.

### Directory provisioning (SCIM)

- The SCIM token is a gateway API key with the `scim` scope alone. It
  reaches only `/scim/v2`. No other scope, console session, or disabled
  authentication mode reaches `/scim/v2`. Evidence:
  `TestSCIMScopeStandsAlone` and `TestOnlyIssueSCIMIssuesTheSCIMScope` in
  `internal/apikey`, and `TestSCIMTokenIsolation`,
  `TestSCIMTokenRequiredWhenAuthenticationIsDisabled`, and
  `TestCachedAuthorizationRefusesSCIMToken` in `internal/server`.
- Only an admin issues or rotates the token, through
  `POST /api/v1/admin/scim/token`. The response shows the secret one
  time, and Starport keeps only its hash. Rotation removes each earlier
  token. An auditor reads only the token state.
- A directory user links to a person only at that person's first arrival
  with a verified email. The link is permanent. Starport adopts an
  existing user only when that user's email is verified. Evidence:
  `TestDirectoryUserLinksAtTheFirstVerifiedAuthentication` and
  `TestDirectoryAdoptsOnlyAVerifiedExistingUser` in `internal/identity`.
- `active: false` withdraws the cached authorization of the user, so a
  live session fails on its next request. `DELETE` also removes each
  membership and grant. Usage records and the audit log stay. Evidence:
  `TestSCIMDeactivationRevokesLiveSession`.
- The role mapping reads SCIM groups. A holder of the SCIM token can make
  a user an `admin` or an `auditor` when the operator names a SCIM group in
  `STARPORT_IDENTITY_ROLES_ADMIN_GROUPS` or
  `STARPORT_IDENTITY_ROLES_AUDITOR_GROUPS`. Evidence:
  `TestSCIMGroupMembershipMapsTheRole`.
- A holder of the SCIM token can deactivate or delete any user with a
  verified email, including an admin whose role an admin set in the
  console. This is true with or without a group mapping. Treat the token
  as an admin credential in all cases, and keep one break-glass admin
  outside the directory.
- The console cannot rename or delete a directory team, or change its
  members. Evidence: `TestManagedTeamRefusesConsoleChanges`.
- A directory `userName` is unique without case. A unique index in the
  identity store enforces it, so concurrent creates cannot make two users
  with one `userName`. The loser gets 409 `uniqueness`. Evidence:
  `TestDirectoryUserNameIsUniqueUnderConcurrentCreates` in
  `internal/identity`, and `TestSCIMConcurrentCreateAnswersUniqueness` in
  `internal/server`.
- Each SCIM token has a request limit,
  `STARPORT_IDENTITY_SCIM_REQUESTS_PER_MINUTE`, default 600 a minute. It
  applies when the `/v1` rate limit is off. A request over the limit
  returns a SCIM 429. Evidence: `TestSCIMRequestLimitAnswers429` in
  `internal/server`.

## Audit surface

- Every admin mutation that reaches the store writes one
  actor-attributed record: time, actor, action, subject, and outcome.
  A record never holds a credential value. Evidence:
  `TestMutationHandlersWriteTheAuditTrail` and
  `TestAuditActorNamesEachCaller` in `internal/server/controllers`.
- Each record also holds the source address and the User-Agent of its
  request. The address is the TCP peer, never `X-Forwarded-For`, so
  behind a proxy it is the proxy's address. Evidence:
  `TestAuditSourceUsesTheTrustedClientIP` in `internal/server`.
- The trail rests in the relational `audit_log` table and prunes past
  `STARPORT_AUDIT_RETENTION`, default 400 days. Evidence:
  `TestRepositoryPrunesPastTheRetentionWindow` in `internal/audit`.
- The trail is tamper-evident, not tamper-proof. Each record holds
  `seq`, `prev_hash`, and a SHA-256 `hash` over a versioned encoding of
  its fields. Appends from every replica lock one head row, so they form
  one chain. A prune removes only the oldest run of records and writes an
  anchor in the same transaction. Verification finds an edited, deleted,
  reordered, or unchained record. Evidence: `TestVerifyDetectsAnEditedRecord`,
  `TestVerifyDetectsADeletedRecord`, `TestVerifyDetectsAReorderedRecord`,
  `TestPruneRecordsAnAnchorThatVerificationAccepts`, and
  `TestConcurrentAppendsFormOneChain` in `internal/audit`.
- A database owner can rewrite the whole chain so that it verifies. Only
  a copy of the hashes outside the database exposes that. The
  `audit.recorded` webhook sends each record with its hashes after it
  commits. Delivery never blocks a write, so a full queue drops events,
  which a receiver finds as gaps in `seq`. Evidence:
  `TestAuditRecordsReachTheWebhookStream` in `internal/app`.
- `GET /api/v1/admin/audit` serves the trail under the `admin` or
  `admin:read` scope, and the console renders it at `/audit` with the
  chain status. `GET /api/v1/admin/audit/verify` and
  `starport audit verify` report the first broken `seq` and the reason.
  `GET /api/v1/admin/audit/export` streams the chained records as NDJSON
  that verifies without the gateway. Evidence:
  `TestAuditExportRoundTripReverifies` in `internal/server/controllers`.
- Each role change writes one record. A change through the console or
  the admin route is `user_role.update`. A change that the
  identity-provider mapping made is `user_role.map`. Evidence:
  `TestSettingAUserRoleThroughTheAdminSurface` and
  `TestAMappedRoleChangeIsAudited` in `internal/server/controllers`.
- Each SCIM change writes one record with the SCIM token as the actor,
  `key:<id>`. The actions are `scim_user.*`, `scim_group.*`, and
  `user_role.map`. Token issue and removal are `scim_token.issue` and
  `scim_token.revoke`, with the admin as the actor. Evidence:
  `TestSCIMUserLifecycle`, `TestSCIMGroupLifecycle`, and
  `TestSCIMRoleChangeIsAudited` in `internal/server`.

## Data flows

By default, Starport sends no telemetry and phones no home. With the default
configuration, Starport makes three kinds of outbound connection before a
client sends a request:

- The default `public` catalog source polls the public Starmap catalog
  channel on GitHub each hour. Set `STARPORT_CATALOG_SOURCE=embedded` to
  use the catalog in the binary, or `file` to read a local catalog file.
  Both kinds make no source connection. They do not stop catalog
  acquisition.
- Catalog acquisition runs at startup and every four hours. It is separate
  from the source. It observes the catalog providers and reads the
  models.dev metadata over HTTPS. To stop it, set
  `STARPORT_CATALOG_ACQUISITION_ENABLED=false`, which stops the scheduled
  runs, and set `STARPORT_CATALOG_ACQUISITION_SOURCES=` to an empty value,
  which permits no source to an explicit refresh.
- The status-page poller reads the status page of each routable
  provider whose catalog record declares one, once each minute. No
  separate setting turns it off.

Every other destination stays off until the operator configures it. The
Starmap catalog supplies every provider endpoint, and the
`verify-starmap-ownership.sh` gate refuses a hardcoded provider URL.

The outbound surfaces are:

1. Provider inference APIs, addressed by the catalog and paid with the
   resolved credential.
2. Webhooks, which stay off until the operator sets
   `STARPORT_EVENTS_WEBHOOK_URLS`. HMAC-SHA256 signs each delivery
   with `STARPORT_EVENTS_WEBHOOK_SECRET` under `X-Starport-Signature`.
   An empty secret authenticates nothing, so set the secret with each
   endpoint. A payload carries identifiers and states, never key
   material or prompt content. One event is an exception: an
   `audit.recorded` payload carries the complete audit record. That
   record includes the `source_ip` and `user_agent` of the request and the
   chain fields `seq`, `prev_hash`, `hash`, and `chain_version`.
   Evidence: `TestDispatcherDeliversSignedEvents` and
   `TestKeyLifecycleEmitsNamedEvents`.
3. Provider status-page polling, on by default for providers whose
   catalog record declares a health URL.
4. The Starmap catalog source. The default `public` kind polls the
   GitHub channel each hour. The `github` and `starmap` kinds read the
   repository or server that the operator names.
5. A usage export sink and an OTLP trace endpoint, each empty by
   default.
6. Identity providers and external secret managers, only when
   configured.

Inbound, `GET /metrics` serves Prometheus text. Its labels name the
provider, model, protocol, operation, outcome, token direction, error
class, and the budget scope kind and dimension. No label carries a
caller identity. `STARPORT_TELEMETRY_METRICS` can restrict the route to
`admin` or turn it off.

`starport config` and `starport doctor` redact every field tagged
secret. Evidence: `TestRedactedNeverReturnsSecrets` and
`TestConfigurationSecretFieldsDeclareRedaction` in `internal/config`.

## Budgets and rate limits

- Spend and token budgets bind to an account or a key over fixed UTC
  windows. A team spend budget binds every key of the team. The
  tighter holder refuses first with HTTP 402.
  Evidence: `TestSpendBudgetExhaustionReturns402`,
  `TestTeamBudgetExhaustionRefusesEveryTeamKey`, and
  `TestRequestRulesKeepBothMetersAndOrderAccountFirst`.
- A budget storage error fails closed. Starport refuses the request
  with HTTP 503 and `Retry-After`, and the refusal never invents a
  balance. Evidence: `TestBudgetStorageErrorRefuses` and
  `TestTeamBudgetReadErrorRefuses` in `internal/server`.
- Global rate limiting is on by default at 60 requests per minute per
  key (`STARPORT_RATE_LIMITING_DEFAULT_REQUESTS_PER_MINUTE`).

## Deployment hardening checklist

- Keep the default bind of `127.0.0.1` until the gateway needs remote
  callers, then front it with TLS.
- Set `STARPORT_SECURITY_MASTER_KEY` to 32 or more random bytes and
  store it in a secret manager, not in shell history.
- Enable TLS with `STARPORT_SECURITY_ENABLE_TLS` and the certificate
  and key paths, or terminate TLS at a trusted proxy.
- Run `starport auth rotate` before exposing the console on a
  reachable address, then restart the gateway. The restart invalidates
  every session and ticket that the old token issued.
- Leave authentication required. If a lab needs `--no-auth`, keep the
  bind on loopback so the tripwire holds.
- Keep CORS off (`STARPORT_SECURITY_ENABLE_CORS=false`) unless a
  browser origin needs the API, then name the origins.
- Bound request bodies and timeouts with the `STARPORT_SERVER_*`
  limits. `STARPORT_SERVER_MAX_REQUEST_SIZE` caps bodies at 32 MiB by
  default.
- Restrict `/metrics` with `STARPORT_TELEMETRY_METRICS=admin` when the
  scrape network is not trusted.
- Set `STARPORT_AUDIT_RETENTION` to the window your compliance regime
  requires, and export usage if you need longer evidence.
- Configure a webhook receiver outside the database host and store the
  `audit.recorded` hashes there. Run `starport audit verify` on a
  schedule, and compare its result with those hashes.
- Upgrade every replica together, so that no older replica writes a
  record without a chain position.
- Keep GitHub Actions supply-chain pins intact. The
  `verify-action-pins.sh` gate refuses an unpinned action.

## Code scanning suppressions

CodeQL runs from `.github/workflows/codeql.yml`. The Go and Python analyses
also run the alert-suppression query, which marks each result that a
suppression comment covers. Code scanning does not read that mark. Thus the
workflow removes each marked result from the SARIF file before the upload, on
every branch and pull request. It writes each removed result (query ID, file,
and line) and the total count to the step summary of that run and to the job
log. The workflow switches off diff-informed analysis
(`CODEQL_ACTION_DIFF_INFORMED_QUERIES: "false"`), so a pull request run also
analyzes the full tree and its list is complete.

This changes the trust control:

- A suppression comment takes effect in the pull request that adds it. The
  review of that comment is the only control on the suppression.
- A suppressed result does not appear in the Security tab. No dismissed alert
  records it.
- An alert that was open at an annotated line closes as "fixed", not as
  "dismissed".
- The step-summary list in each CodeQL run is the audit record of what the
  comments remove.

If you remove the comment, the next run opens the alert again.

The rule:

- Use `codeql[<query-id>]` only for a proved false positive. Put the proof in
  the pull request.
- Put the reason in the same comment, after the bracket, for example
  `// codeql[go/weak-sensitive-data-hashing] Integrity hash over audit
  fields; no password reaches it.` In Python, start the comment with `#`.
- Put the comment on its own line, directly above the flagged line, with the
  same indentation. It covers that one line only.
- Never use it on a real finding. Fix the code.
- Do not use the legacy `lgtm` forms. The same query reads them as a
  suppression.
- In Python, do not write a bare `# noqa`. The Python query reads it as a
  suppression of every result on its line. Write `# noqa: <code>` with a
  colon.

The `verify-codeql-suppressions.sh` gate refuses a comment without a reason, a
malformed comment, any `lgtm` form, a bare Python `# noqa`, and any
suppression in a file that holds a confirmed real finding
(`internal/credentials/encryption.go`).

## Verification gates

| Gate | Holds |
| --- | --- |
| `verify-auth-onboarding.sh` | credential-idea separation, required-by-default auth, the exposure tripwire |
| `verify-console-session-grants.sh` | one set of session grants, constant-time token compare, the exposure rule |
| `verify-credential-sharing.sh` | the relational contract, BYOK policy, grant-scoped shared credentials |
| `verify-enterprise-readiness.sh` | the audit trail, signed webhooks, and this document's link from the README |
| `verify-doc-links.sh` | every link in this document resolves |
| `verify-action-pins.sh` | pinned GitHub Actions |
| `verify-codeql-suppressions.sh` | each CodeQL suppression comment has a reason, is well formed, and avoids a real finding |
| `verify-dependency-direction.sh` | package dependency direction around the credential seams |

Run any gate with `bash scripts/<gate>.sh` from the repository root.
