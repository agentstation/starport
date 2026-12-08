# Changelog

This file carries the summary for each tagged version. The GitHub release for a tag carries the generated commit list.

## Unreleased

### API compatibility

- `encoding_format: "base64"` embeddings return a base64 string from each provider. Starport asks the provider for floats and encodes the vector at the response boundary, for fresh, cached, and batch results (#556).
- A `/v1/responses` stream that fails after it starts ends with a `response.failed` event. A failure before the stream starts sends an `error` event (#556).
- A `:free` model variant with no zero-price offering gets 400 `invalid_request_error` with `param=model`. Before, it got 503 "no models available". A model with no available route still gets 503 (#562).

### Identity and access

- Identity users get one of three roles: member, auditor, or admin. An auditor gets the new `admin:read` scope, which allows only GET and HEAD on admin routes. Map groups and verified emails to roles with `STARPORT_IDENTITY_ROLES_{ADMIN,AUDITOR}_{GROUPS,EMAILS}`. An admin can set the role of an unmapped user (#539).
- Starport signs people in through any OpenID Connect issuer, for example Okta, Entra ID, or Keycloak. It verifies the ID token signature, the issuer, the audience, and the expiry, and it keeps an email only when the issuer verified it. Configure it with `STARPORT_IDENTITY_OIDC_*` (#543).
- `/scim/v2` provisions users and groups from a directory over SCIM 2.0. The SCIM token is a gateway key with only the `scim` scope. `active: false` ends a live session at its next request and keeps the grants dormant (#544).
- The store enforces a unique SCIM `userName` without regard to case. A duplicate gets 409 `uniqueness`. User filters run in SQL. `STARPORT_IDENTITY_SCIM_REQUESTS_PER_MINUTE` limits SCIM requests, 600 a minute by default (#549).
- The console session cookie is Secure behind a TLS proxy that sends no `X-Forwarded-Proto`, when the request host is the host of a configured https public origin (#548).

### Configuration

- `serve` and `dev` apply `STARPORT_LOGGING_LEVEL`, `FORMAT`, `OUTPUT`, and `FILE_PATH`. Before, each line went to stderr at the info level. The default output is stderr. If the log file does not open, Starport logs a warning and uses stderr (#557).
- Tracing exports to the OTLP endpoint in `config.env`. A general endpoint gets the `/v1/traces` path (#557).
- The `auth` commands read the data root from `config.env`, so they use the same local admin token file as `serve` (#557).
- `starport diagnosis` names the `config.env` that `serve` reads. After a local upgrade on macOS, that is the file at the previous default location (#562).
- `starport config paths` reports the scheduler identity that the catalog runtime directory retains, and its origin: `configured` or `instance_seed`. The `--json` report puts it in `scheduler_identity`. Use the value as the `--identity` of `starport migrate runtime`. The command reads the ownership record and the instance seed and takes no lock (#584).
- When the first run of `serve` or `dev`, or `auth bootstrap --recover`, cannot print the new gateway key, the rollback of the local setup runs to its end. Before, it stopped after 5 seconds, so a slow machine kept a ready or partial setup with a key that nobody saw. When `auth bootstrap` cannot print the key, the release of the key in configured storage still stops after 5 seconds.

### Audit

- Each audit record is in a SHA-256 hash chain. `starport audit verify` and `GET /api/v1/admin/audit/verify` report the first broken record. A prune keeps an anchor, and it runs at most once an hour (#542).
- `GET /api/v1/admin/audit/export` streams the records of a time window as NDJSON with the chain fields. Each record also goes out as an `audit.recorded` webhook event (#542).
- Each record stores the TCP peer address and the User-Agent (#542).
- Upgrade all replicas together. An older replica writes records that break the chain (#542).

### Configuration authority

- A reused operation ID with a changed source credential gets `ErrOperationConflict`, and nothing is written. Before, the retry could look the same as the first request, because the public checksum leaves secrets out (#560).
- The error for the removed `STARPORT_CATALOG_REFRESH_ON_START` names `STARPORT_CATALOG_SOURCE_STARTUP_POLICY` and `STARPORT_CATALOG_SOURCE_REFRESH_MODE` (#560).
- The fleet retention capacity error no longer names a "run collection" action, because no such action exists (#560).
- `config show` and `config validate` help says that they read the local configuration input (#560).

### Shared storage

- A Valkey failover test measures budgets and rate limits across a primary promotion. Budgets had no overspend. A rate limit of 20 admitted 28 (#540).
- Rate-limit counter writes are fenced across a Valkey promotion. After a promotion, a request that a rate limit meters gets 503 with `Retry-After: 1` until an operator approves the promoted node (#550).
- The upgrade runner registers the v1.2 path from a v1.2.1 shared deployment. It has nine steps, from the writer fence to the recovery approval, and a dry run that writes no store. Each v1.2.1 file and job asset moves to the address where the current runtime reads it. A run resumes after a process exit at each step. A rollback before approval restores the v1.2.1 keys, objects, and team rows, and a rollback after approval refuses. A rollback refuses before it changes a store when the recovery witness holds a record that is not this upgrade's. Upgrade finish deletes the unchanged source keys only after the first gateway start on the upgraded stores (#588).
- `starport upgrade inspect|run|rollback|finish` runs the v1.2 upgrade on the configured PostgreSQL, Valkey, and object stores. Each subcommand takes `--operation`, an absolute `--journal` directory with owner-only permissions, and `--key-reference`. `run` also takes `--fence-evidence`, and a resume with different flags refuses. `--json` prints one envelope with a `command` field (#589).
- A shared gateway does not start on relational storage that v1.2 wrote or that an upgrade did not complete. Before, startup applied the new migrations and chained the audit records before it refused. Now startup reads the schema history and the recovery record first and refuses without a change. The error names `starport upgrade`. The refused states are the v1.2 schema with no recovery record, a later schema with no recovery record, and a closed epoch-1 recovery record. A local gateway migrates its own database as before (#581).
- `starport upgrade` also converts a shared deployment of v1.2.0. The upgrade drops the v1.2.0 Valkey key `catalog_remote_generation:v1:current`. The key holds only the ID of a catalog generation that the upgrade copies. A v1.2.1 deployment that ran v1.2.0 before can also hold the key. On a v1.2.0 fixture with PostgreSQL, Valkey, and MinIO, `inspect`, `run`, the first gateway start, `finish`, and the rollback tests pass.

### Jobs

- A provider-polled video job whose asset fetch does not succeed stops the fetch at the retention deadline. After the deadline, `asset_status` is `expired` and the content route answers 410 (#558).
- The batch list returns the newest batches. Before, it could omit the newest batch of an account with more than 100 batches (#558).
- The docs do not claim a backoff between provider polls. The caller sets the poll cadence, and the job lifetime limits automatic polls (#558).
- The video job list returns the newest jobs. Before, it could omit the newest job of an account with more than 100 video jobs (#561).
- An unconfirmed native video submission reports `owner_deadline_at` and `owner_deadline_status` (`not_reached` or `passed`) in the job API and the admin reconciliation view. A dispatch that is still active and one whose worker ended with no answer no longer look the same. Evidence is still necessary to close the job (#569).

### Console

- A first run with no servable chat model shows a path to Providers. Overview counts routable models (#538).
- Usage, audit, settings, files, jobs, batches, members, and teams fit a phone and use one error view with a retry. After a failed usage read, the page shows no count and no export. Members and teams show the not-configured state when no identity provider is configured (#587).
- Fixes for keyboard focus, placeholder contrast, and phone-width layout. All routes use one page header (#538).
- The credential check in the apply dialog says that Starport holds the stored credential. It does not claim that the provider accepted the credential (#559).
- The console loads in the stored theme on the first frame and logs no CSP errors. The theme bootstrap is the file `theme-boot.js`, and fonts are not inlined (#576).
- A console session has its own request meter: 10 times the deployment default, at least 600 a minute. A limit stored on the key or the account still applies. A 429 names the meter that refused (#576).
- An unknown console address opens the console with a "not found" page. API and machine paths keep their own 404 (#576).
- Model and provider pages use one set of state labels, and provider detail shows one health verdict. Catalog tables fit a phone, long IDs can be read in full, credential fields have visible labels, and failed reads use one error view (#586).
- The light text colors meet AA contrast. On a phone, every shared control is at least 44 px. Tables drop low-priority columns on a phone, and failed requests show one error view with a retry (#580).
- The shell and page header paint at once, and a hung read stops after 15 s. The catalog chip and panel show one state and name their sources. The phone sheet scrolls to Settings, chat puts no focus in a control at load, and the shell, home, catalog panel, and chat use one error view with a retry (#585).
- With every read failing or hung, each route shows the failed-read view in less than 20 s. Before, the access check and the page read ran one after the other, so a failure took about 30 s. The other reads on the overview, documents, files, jobs, and provider pages also start when the address opens, not after the main read ends. The members and teams pages show a refused identity read at once, with the gateway's message, not after two more tries. Every checked box and radio shows the accent, not the browser's blue. Prices read "—" when a side is unknown and "Free" only when both sides are 0. The catalog panel opens with focus on its heading. The model pickers and the settings authentication section state a failed read. A model chip field keeps its label as the name of its text box, and a click on the label no longer removes the first chip. Small controls in chat, keys, and accounts are at least 24 px, and 44 px on a phone.
- `GET /api/v1/admin/providers` adds `shared_credentials` to each provider: the count of shared credentials that serve it. The field is absent when the shared plane could not be read. The providers list no longer shows "healthy" beside "Not set" for a provider that a shared credential serves.
- `GET /api/v1/authors` adds `has_logo` to each author. The authors page requests a logo only when one exists.
- The documentation pages use the console's icon, so the first visit no longer logs a 404 for `/favicon.ico`.
- The console's plain tables (files, jobs, batches, documents, members, teams, preset revisions, provider spend, and catalog price changes) share one `Table` component with the same panel, header, padding, and cell type. The members table headers now name their column scope. A lint rule keeps new tables on the component.
- On a phone, a plain table cell uses 4 px less side padding, so the provider spend and teams tables fit a 390 px screen. Before, they scrolled sideways.
- The provider credential card follows the console's one credential rule. When the gateway could not read the shared credentials, the card shows "Unknown". Before, it said that nothing paid the provider. When the status counts a shared credential, a failed credential list read no longer makes the card say that nothing pays.
- The model detail header and the chat turn take the author's `has_logo` from the authors list. An author with no logo shows its initials and the console requests no logo. Before, each of these surfaces requested the logo and received a 404.

### Catalog

- Source selection, the tokenizer hint, and response evidence read Starmap facts through `internal/catalog` (#541).
- The release workflow refuses a Starmap pin that is not a tag, unless the change after the nearest tag is only catalog data (#541).
- A catalog sync that pins a Starmap commit with code changes gets the `starmap-code-change` label and does not auto-merge (#541).
- A catalog sync updates the bundled Starmap catalog (#533).
- A gateway that selects the embedded catalog source reports `fallback: false` and a healthy source in its status (#559).
- A baseline promotion evaluates the request again when the fleet head changes between its read and the promotion. Before, a republication of the same generation by a scheduled run of the leader, for example after the leader took the lease again, refused the request with "the fleet head changed before promotion".
- A fleet catalog acceptance (`AcceptPublication`) and a fleet catalog commit (`CommitPublication`) read the retained publication before they take the 30-second maintenance lock, and then confirm the same publication under the lock. Before, under load, an acceptance failed with "changed during route validation", and a commit of a generation that the fleet already retained failed with "write conflict", when the read took more than 30 seconds.
- A fleet generation acquire (`AcquireGeneration`) saves its reader claim under the 30-second maintenance lock, releases the lock, and then reads the generation. The claim keeps the generation through a collection during the read. Before, the acquire held the lock for the full read, so a collection or another fleet write in that time failed with "catalog maintenance is busy". An acquire whose caller cancels it during the read now removes its claim.

### Site

- Cmd+K and Ctrl+K open the docs search on the splash page (#559).
- The docs sidebar has one Documentation item, and each docs page has a footer with the source, releases, and license links. The 404 page has search and links to each docs section. Search marks the matched words and shows at most three rows of a page. On a phone, Escape closes the docs menu (#578).
- The docs use the brand type, a 720 px reading column, labelled code blocks, and tables that fit at desktop width. Build facts and an "Edit this page" link close each page (#579).
- The splash journey loads after the first paint or on the first input, and a carry between chapters takes less than a second. With reduced motion, the nav marks the chapter on screen. On a phone, diagrams name the neighbours they cut, and the splash controls are at least 44 px (#582).
- The splash page loads each brand font face one time. Before, it declared the six faces again in its own stylesheet.
- Each header cell of a docs table has `scope="col"`, so a screen reader ties each body cell to its column. Before, the header cells had no scope.

### Security

- An advanced CodeQL workflow replaces the default setup. A `codeql[<query-id>]` comment above a line removes that result before upload. Each run lists the removed results in its step summary (#547).
- Reviewed comments close eight CodeQL false positives (#552).
- The security posture document matches the code. A budget storage error refuses the request (#536).

### Routing and billing

- A chat request that routing refuses does not pay for document recognition first (#555).
- When a `max_price` cap refuses each route, the API answers 400 `invalid_request_error` with `param=provider.max_price`. Before, it answered 503 (#555).
- `X-Cache-Write-Cost` and `X-Cache-Read-Cost` use the cache rates of the offering and the measured cache tokens. A header whose input is unknown is not sent (#555).
- `GET /v1/models/{id}` resolves an exact provider offering name that the disclosure policy permits (#555).
- The cache cost headers use the `text_chat` billing contract of the offering, the same valuation that prices a text chat turn without cache markers. A price in another currency, a tiered price, or a price that is not effective yet gives no header. A cache class that the contract does not declare gives no header for that part. Until a catalog sync brings the derived billing contracts, most offerings have no such contract, so most responses have no cache cost headers.
- The cache cost headers use exact decimal arithmetic. Each value rounds upward to the next whole microUSD, so a cost above zero never reads as `0.000000`. `X-Cache-Total-Cost` rounds one time over both parts.
- The usage cost of transcription and media turns uses exact decimal arithmetic and rounds upward one time to a whole nanoUSD. Before, a float sum rounded to the nearest nanoUSD, which can differ by 1 nanoUSD. A negative or non-finite catalog rate gives no cost.

### Build and CI

- The Compose probe deadline is 90 seconds, and the macOS artifact upload retries one time (#537).
- Each native test group gets a timeout inside the step deadline, so a hung test fails with output before the job limit. On windows-2025, CI logs runner resources each minute (#545).
- CI uses fewer runners. A pull request that changes only documentation runs no Go test job, and one that also changes the console runs only the ubuntu-24.04 native job, without the catalog and application packages. A push to `main` runs no race detector in the native suite and its shards. The nightly run keeps race on every platform and runs the macOS catalog package in four shards. Each release tag runs the complete CI with race before publication. A new workflow reruns a failed CI run whose job got no hosted runner (#583).

### Docs

- The storage migration topic tells how to upgrade a shared v1.2.1 deployment in its own stores. The procedure uses `starport upgrade inspect`, `run`, `rollback`, and `finish`. It names the supported sources, and the dumps and credential rotation before `run`. It names the refusals of each command, of `finish` before the first gateway start, and of a gateway on stores that `run` did not complete. It also names the rollback window and the job and catalog results after the upgrade.

## v1.4.2

### Catalog

- Two catalog syncs update the bundled Starmap catalog. Starport pins Starmap `v0.17.4-0.20261127012934-6b676aa60984` (#527, #530).
- The Sync Starmap catalog workflow checks the signed Starmap publication channel each hour. It opens one pull request that pins the promoted Starmap commit (#526).
- Before a release tag, run the Sync Starmap catalog workflow on `main` (#526).

### Build and CI

- Video billing tests no longer depend on catalog prices (#528).
- Native CLI tests have 30 minutes to finish under the race detector (#529).
- Windows native test runs stop after 120 minutes. The CI artifact keeps every test event (#532).

## v1.4.1

- On macOS, `dev` and `serve` move verified local configuration and catalog runtime state to the current defaults (#525).
- An interrupted move resumes at startup. The original configuration stays in a private backup (#525).

## v1.4.0

### Breaking changes

- The default port is 7827. Set `STARPORT_SERVER_PORT=8080` to keep the old port. Compose users set `STARPORT_PORT=8080` (#443).
- `starport auth bootstrap` replaces `starport init`. The first run of `serve` or `dev` initializes a clean local root (#444, #445, #446).
- `starport auth bootstrap --name` creates the first gateway API key in configured shared storage. `starport auth bootstrap --recover` retries an interrupted local setup (#446).
- `starport dev` keeps its keys and data across runs on the platform storage root. `starport dev --ephemeral` keeps nothing, as `dev` did before (#445).
- `starport dev` uses the same default local paths as `serve` (#445). Files of a release before v1.3.0 at an earlier default path stop `dev` at startup. `starport config paths --legacy` lists those files.

### Developer experience

- The gateway binds its port before it opens a browser or prints a link (#447).
- When port 7827 is busy, `dev` tries 7373, 7678, 20 random ports in 7000–7999, and then any free port. It prints the busy port and the bound port (#447, #453).
- An explicit port setting turns off the fallback. `serve` never falls back (#447).
- `starport ui` and `starport auth url` name the bound port (#447).
- One gateway holds one state root. A second gateway on the same root fails and names the running gateway (#453, #454).

### Fixes

- `STARPORT_FILES_PATH` takes effect (#451).
- `dev` and `serve` bind before the first-run key prints, so a busy port leaves the root clean (#453).
- On Windows, `WSAEACCES` counts as a busy port (#453).
- A stale endpoint record no longer looks live when another process reuses its process ID (#453, #454).
- Backups omit the endpoint record and its lock, so an older binary restores them (#453, #454).
- Windows blob retirement runs one replace at a time and retries a blocked replace (#430).

### Documentation and media

- The README and the site lead with persistent `dev` (#448).
- Current CLI and Console recordings with transcripts and reproduction steps (#435, #436, #452).
- The README first-request recording comes from the attested v1.3.0 archive (#429, #433).
- The splash page is a scroll journey (#427).

### Build and CI

- Go 1.27.2 and `golang.org/x/net` v0.60.0 fix GO-2026-6613 and GO-2026-6617 (#438).
- Starport pins Starmap v0.17.3.
- CI fixtures and the Dockerfile base images come from `ghcr.io/agentstation/fixtures` (#440, #459).
- The site deploys after a successful tag release (#458).
- Dependency group updates (#420, #421, #422, #455, #456, #457).
- Test and CI stability fixes (#428, #450, #454, #460, #461, #462, #463).
- Development, CI, and releases use Go 1.27.4 (#513).
- Pull request CI runs Linux catalog and application race tests in parallel (#515, #521).

### Upgrade notes

- Replace a scripted `starport init` with the first run of `serve` or `dev`. For shared storage, use `starport auth bootstrap --name`.
- A client that uses port 8080 must move to 7827 or set `STARPORT_SERVER_PORT=8080`.
- Use `starport dev --ephemeral` for a clean gateway on each run.

## v1.3.0

Starport v1.3.0 is the Starport half of the qualified catalog release pair. It pins Starmap v0.17.0.

### Catalog authority

- Starmap catalog authority gates every request admission. The gateway proves authority startup before it allows a response.
- The runtime integrates the catalog lifecycle, memory authorization, and isolated caches.
- The runtime fences fleet publication, and shared acquisition state recovers after an outage.
- The fleet leader promotes the packaged baseline.
- Usage records preserve recognition billing units and measured usage.

### Recovery

- Verified backups, restricted restores, guarded replay, and imported-state inspection.
- Closed recovery positions with native owner controls and independently retained history under closed import barriers.
- Populated adoption across the native, recovery, application, and command owners.
- The recovery measurement harness, backup write-history, and the fleet restore activation.
- Gateway admission withdraws after closure without a forced observation.
- A populated workload qualifies the local-to-shared migration.

### Configuration and storage

- Starport uses separate platform roots for configuration, data, state, and cache. Earlier releases kept data below the configuration directory. Startup refuses to start while files remain at an earlier default path. `starport config paths --legacy` lists those files (#384).
- One deployment configuration authority with shared SQL revisions.
- Configuration operations, field saves, and receipts in the console and the API.
- Paid-operation budgets reserve work and recover durable work safely.
- Complete local and shared storage recipes, qualified on Valkey 7.2.14 and PostgreSQL 16.15.
- The configuration loader keeps the installation default destination approvals.

### Documentation and console

- An operator documentation site at `/docs/` with a generated settings and file reference, a docs archive, and the accessibility targets.
- Deployment recipes and read-only Compose recipes.
- The README follows the first-use sequence and qualifies the candidate installs.
- The console completes the configuration view, refreshes run state, and reports chat readiness.
- The console adopts shadcn 4.21 and the shadcn lint.

### Build

- Go 1.27.1 for development, CI, and releases.

### Features

- `STARPORT_<PROVIDER>_INFERENCE_BASE_URL` approves one replacement inference origin for one provider. It applies to environment credentials only.

### Fixes

- The configuration loader no longer materializes an empty inference destination approval set. Each build after #384 denied every inference destination with a 503. The `1.2.2-next` candidate carries the defect. The v1.2.0 release does not carry the defect.

## v1.2.0

### Enterprise readiness

- A Prometheus scrape at `/metrics`, OpenTelemetry traces over OTLP, usage record sinks, and an activity export.
- A durable admin audit log at `/api/v1/admin/audit` with a console page.
- Signed webhook eventing.
- The `/v1/responses`, `/v1/batches`, and `/v1/moderations` surfaces.
- Traffic spread inside the ranking band and shared provider health through the distributed store.
- A guardrail hook with built-in PII and moderation checks that fail closed.
- Team spend budgets across every attributed key.
- An opt-in semantic cache beside the exact response cache.
- Presets as immutable revisions with pins and rollback.
- An agent surface: `starport agent setup` and `starport models search` or `show` with `--json`.
- A security posture document.

### Console polish

- shadcn primitives on Base UI: dialog, sheet, popover, menu, tooltip, toast, skeleton, and command palette.
- Query factories and route loaders own every read. List state lives in the address.
- A shared data table with sortable columns and footers, a formatting vocabulary, and relative time.
- Charts with interval buckets and a series legend.
- Settings sections, system info, a webhook summary, and budget meters.
- Audit investigation tools, usage guardrail fields, a usage export, and a batches panel.
- Copy and form polish across the shell, the catalog, providers, accounts, and chat.
- A docs page in sync with the sidebar through a navigation coverage test.
- Small screens: a navigation sheet, a picker bottom sheet, 44 px touch targets, and no horizontal overflow at 375 px.

### Fixes

- Repair of a corrupt identity hash-index record on delete.

## v1.1.0 and earlier

See the GitHub releases.
