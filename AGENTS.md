# Starport agent instructions

Starport is an LLM inference gateway. It provides OpenAI-compatible routes at
`/v1` and OpenRouter-compatible routes at `/api/v1`.

## Work control

- Use `docs/TASKS.md` to select, resume, or update roadmap work.
- Read `docs/ARCHITECTURE.md` before an architecture change.
- For work that an active plan covers, follow that plan and update its
  ledger and evidence as work completes.
- Preserve unrelated worktree changes.
- Prefer direct breaking changes before the first release. Do not add legacy
  provider names, storage prefixes, or compatibility paths.

## Ownership boundaries

- Starmap owns provider IDs, model IDs, provider services, model offerings,
  capabilities, and prices.
- Starmap also owns catalog-acquisition authentication, status sources, and the
  immutable catalog generation.
- Starport owns inference credentials, account identity, routing policy,
  availability state, execution, caching, rate limits, and HTTP protocols.
- Derive provider and model facts from one Starmap snapshot. Do not add local
  provider switches, endpoint tables, model lists, or price defaults.
- Keep provider model IDs exact and opaque.
- Keep catalog-acquisition credentials separate from inference credentials.
- Keep gateway API keys separate from provider credentials. A gateway API key
  authenticates a caller to Starport. A provider credential pays a provider.
- BYOK means the account supplies its own provider credential.
  The operator supplies shared credentials. The process environment supplies
  environment credentials.
- Keep Starmap acquisition, source, and sync option imports in
  `internal/catalog`. Application composition uses the catalog-owned refresh
  contract.

## Module responsibilities

- Put canonical inference types in `internal/inference`.
- Put catalog projection and generation rules in `internal/catalog`.
- Put deterministic route planning in `internal/routing`.
- Put attempt state and retry budgets in `internal/execution`.
- Put provider failure normalization in `internal/failure`.
- Put request credential placement in `internal/providers/auth`.
- Put the provider credential sources, their scopes, and the selection
  strategies in `internal/providers/keyring`. It owns the words `environment`,
  `shared`, `byok`, and `anonymous`. No other package restates them.
- Put account identity, account-wide limits, and the default credential
  strategy in `internal/account`. Put the limit vocabulary itself in
  `internal/limits`, which both a gateway API key and an account use.
- Put the gateway authentication mode and its exposure rule in
  `internal/authmode`. Put the local admin token, launch tickets, and console
  sessions in `internal/localauth`.
- Put cloud credential acquisition in `internal/credentials/cloudchain`.
- Put safe provider runtime projections in `internal/providers/state`.
- Put canonical response cache records in `internal/response/cache`.
- Put stored file records, purposes, retention, and the stored-byte bound in
  `internal/files`. Put the bytes themselves in `internal/blob`, which owns the
  `filesystem` and `objectstore` backends and names the selected one. No other
  package names a backend, a bucket, or a storage path.
- Put document reading in `internal/document`. It owns the text layer, the page
  count, and the scanned verdict, and it reaches no network address. The engine
  vocabulary lives in `internal/inference`, and the billing basis and prices come from the
  catalog.
- Make `internal/proxy` depend on `CacheManager` and
  `connectors.LeasingRegistry`, not concrete cache or registry adapters.
- Put protocol codecs in `internal/protocol/openai` and
  `internal/protocol/openrouter`.
- Keep composition in `internal/app` and HTTP wiring in `internal/server`.
- Access persisted identity, provider credentials, rate limits, presets, and
  response cache records through their concept-owned repositories.

## Required evidence

Run the checks that match the changed behavior. Before a pull request, run:

```bash
bash scripts/verify-starmap-ownership.sh
bash scripts/verify-v1-architecture.sh
bash scripts/test-dependency-direction-verifier.sh
bash scripts/verify-dependency-direction.sh
bash scripts/verify-catalog-driven-providers.sh
bash scripts/verify-package-layout.sh
bash scripts/verify-readme-quickstart.sh
bash scripts/verify-v1-release.sh
bash scripts/verify-release-workflow.sh
bash scripts/verify-developer-experience.sh
bash scripts/verify-doc-links.sh
bash scripts/test-doc-link-verifier.sh
bash scripts/verify-codeql-suppressions.sh
bash scripts/test-codeql-suppression-verifier.sh
bash scripts/verify-openrouter-parity.sh
bash scripts/verify-console-modernization.sh
bash scripts/verify-auth-onboarding.sh
bash scripts/verify-console-session-grants.sh
bash scripts/verify-model-modalities.sh
bash scripts/verify-files-api.sh
bash scripts/verify-async-media-jobs.sh
bash scripts/verify-document-parser.sh
bash scripts/verify-reranking.sh
bash scripts/verify-catalog-performance.sh
bash scripts/verify-credential-sharing.sh
bash scripts/verify-enterprise-readiness.sh
bash scripts/verify-console-polish.sh
bash scripts/verify-action-pins.sh
bash scripts/benchmark-overhead.sh
bash scripts/smoke-first-run.sh
pnpm -C console check
go test ./...
go vet ./...
make lint
make build
bash scripts/smoke-openrouter-sdks.sh
```

`verify-catalog-driven-providers.sh` needs a Starmap source tree. It reads
`../starmap` by default. Set `CATALOG_DRIVEN_STARMAP_ROOT` to select another
tree, such as the published module that CI resolves.

Add contract tests at each changed boundary. Do not weaken tests or verification
guards to hide a defect. Report skipped optional SDK checks as `UNVERIFIED`.

This list covers all PR gates except three release checks. The Release
Snapshot job owns them. They read the goreleaser `dist` tree.
The checks are `verify-release-binaries.sh`, `verify-release-archives.sh`,
and `verify-homebrew-cask.sh`.

Keep the list and the required CI jobs in step. A gate
that no workflow runs cannot report a regression.

`scripts/verify-openrouter-parity.sh` guards the shipped OpenRouter parity
surface (conditions `ORP-V01` through `ORP-V17`) and runs in CI. It grows only
when OpenRouter publishes a route outside the media surface.

`scripts/verify-auth-onboarding.sh` checks credential boundaries. Gateway keys only
authenticate callers. The console needs no gateway key. The gateway requires
authentication unless the operator disables it.

Only account credentials
qualify as BYOK. The process environment and operator can also supply credentials. It is
terminal at 26 conditions (`AON-V01` through `AON-V26`) and runs in CI.

`scripts/verify-console-session-grants.sh` checks one registry of console session grants.
Local grants accept launch tickets and pasted local admin tokens. The identity
grant stays inactive until an operator configures a provider. Then
`internal/identity` handles OAuth and the composition root supplies the grant.

The first page outside the shell states its trust scope. Only identity grant
surfaces use the words *sign in*. It is terminal at 16 conditions (`CSG-V01` through
`CSG-V16`) and runs in CI.

`scripts/verify-model-modalities.sh` checks modality terms, operations, and
the catalog mapping for each offering. It checks eight media routes, two media
scopes, and the console filter for output modalities. It is terminal at 26 conditions
(`MMD-V01` through `MMD-V26`) and runs in CI.

`scripts/verify-files-api.sh` checks five routes and two scopes. It checks
records in `internal/files` and bytes in `internal/blob` across both backends.
It covers retention, byte limits, stored file references in chat requests,
and the console file view. It
is terminal at 22 conditions (`FIL-V01` through `FIL-V22`) and runs in CI.

`scripts/verify-async-media-jobs.sh` guards the asynchronous job surface. It
covers the job record, its five states, the six video routes, and their one
scope. It covers the provider job identifier that never reaches a caller. It
covers the retention window, the outstanding job bound, the poll budget that
retains unresolved work, explicit reconciliation, and the console jobs page. It is terminal at 18
conditions (`AMJ-V01` through `AMJ-V18`) and runs in CI.

`scripts/verify-document-parser.sh` guards the document parser plugin. It covers
the typed `file-parser` option and the two engines this gateway runs. It covers
the refusals an unknown engine and an unenforced plugin draw. It covers the
in-process read that reaches no provider. It covers the recognition route, its
page or token charges, the extraction cache, the spend bound, and the console view of
what recognition cost. It is terminal at 20 conditions (`PLG-V01` through `PLG-V20`) and
runs in CI.

`scripts/verify-reranking.sh` guards reranking. It covers the canonical types,
the transport descriptor, and the connector call. It covers the two codecs and
every wire name each one owns. It covers the two routes and the `rerank:write`
scope that stands alone. It covers operation-aware planning and the document
bound.

It covers the search unit in the usage record and the spend refusal before the
provider call. It covers the console surface that names what a model serves. It
is terminal at 22 conditions (`RNK-V01` through `RNK-V22`) and runs in CI.

That gate owns the media surface alone. The parity gate
`scripts/verify-openrouter-parity.sh` keeps its own count of 17 and its own
stated meaning, so a new media route does not move it. Re-open the split when OpenRouter changes a route that
the parity gate already guards.

`scripts/verify-credential-sharing.sh` guards the credential-sharing and
identity campaign. It checks SQLite, PostgreSQL, and MySQL in `internal/sqlstore`.
It covers multiple credentials per provider and grants per credential in
`internal/providers/keyring`. It checks operator BYOK policy and account
access to providers and models in `internal/account`.

It covers account
template defaults and users, teams, and account grants in `internal/identity`
through gothic OAuth or WorkOS SSO. It also checks the console views. It is terminal at 23 conditions
(`CSH-V01` through `CSH-V23`) and runs in CI.

`scripts/verify-enterprise-readiness.sh` guards the enterprise-readiness
campaign. It covers Prometheus metrics, distributed traces, usage export,
the audit log, webhooks, moderation, and guardrails. It also checks team
budgets, the semantic cache, preset revisions, catalog verbs, and the embedded
skill. It covers the IDENTITY-001 repair in the `internal/apikey` hash index. It is terminal
at 33 conditions (`ENR-V01` through `ENR-V33`) and runs in CI.

A console change runs `pnpm -C console lint` and fixes every error before the
other checks. Follow `DESIGN.md`. Components in `console/src/components/ui`
own their styles.

Call sites add layout only. Use CSS custom properties for
dynamic values. Add variants or sizes to components. Keep lint rules active.

Read `.agents/skills/shadcn` before console changes. The lock file
`skills-lock.json` pins this skill. The Claude directory links to it.

Use branches with the `codex/` prefix unless the task gives another name. Use
pull requests as the primary repository update method.
