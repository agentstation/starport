# Releasing Starport

This document is for maintainers who cut a Starport release. It covers the
release gate, the bundled catalog sync, the release workflow, and the
publication of the documentation site. For the local release snapshot and the
pull-request gates, refer to [DEVELOPMENT.md](DEVELOPMENT.md).

## Release gate

Run these checks on the release commit before you promote an image that you
build from source:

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

The architecture check must exit with status `0` and report zero failed
checks. At this release, it reports `Summary: 11 passed, 0 failed`. The raw
HTTP smoke checks must pass. An optional SDK check can report `UNVERIFIED`. Do
not report an unverified SDK as compatible.

## Sync the bundled catalog

The `Sync Starmap catalog` workflow (`.github/workflows/starmap-catalog.yaml`)
runs each hour at minute 41, and a maintainer can start it by hand. It runs on
`main` only. It checks the signed publication channel of Starmap, verifies the
embedded generation, and pins the Go module at the promoted commit. A GitHub
App opens one update pull request at a time from the branch
`automation/starmap-catalog/update`.

The merge depends on the change:

- A change of catalog data only: the workflow turns on squash auto-merge.
  GitHub merges the pull request when the required checks pass.
- A change of Starmap code: the workflow adds the `starmap-code-change` label
  and turns off auto-merge. A maintainer must review and merge the pull
  request.

Before you tag a release, run the workflow on `main`. If it opens a pull
request, wait until that pull request merges. Review and merge it yourself when
it has the `starmap-code-change` label. The release builds the Starmap module
version that `go.mod` records at the tag.

The release gate runs `scripts/verify-starmap-pin.sh`. The pin passes when it
is a tagged Starmap version, or a commit that changes only catalog data after
its nearest earlier tag. Otherwise the release refuses the pin. Then tag
Starmap first, and update the pin.

To set up the automation:

1. Install a GitHub App on the Starport repository with write access to
   Contents and Pull requests.
2. Set the `CATALOG_APP_CLIENT_ID` Actions variable and the
   `CATALOG_APP_PRIVATE_KEY` Actions secret.
3. Turn on **Allow auto-merge** in the repository settings.
4. Keep the required checks on `main`.

## Cut the release

The `Release` workflow (`.github/workflows/release.yaml`) starts when you push
a tag that matches `v*`. Its `Release Gate` job runs the release checks before
the build. To recover a failed release, a maintainer starts the workflow by
hand with two required inputs: `tag`, the existing release tag, and
`source_run_id`, the failed `Release` run that owns the exact distribution.

```bash
git tag v1.4.0
git push origin v1.4.0
```

Each release attaches the documentation site as
`starport-docs-<tag>.tar.gz`. The `checksums.txt` file of the release lists its
digest. A gateway of that release serves the same build at `/docs/`.

## Publish the documentation site

The public documentation host is `https://starport.agentstation.ai/docs`. The
`Site` workflow (`.github/workflows/site.yaml`) builds it from `docs/site/` and
deploys it. The host serves one release at a time. To read an earlier release,
use its documentation archive or the `/docs/` path of a gateway at that
release.

`/docs/manifest.json` names the release (`starport_release`), the Starmap
module version (`starmap_module_version`), and the content revision
(`content_revision`). To compare the public site with a gateway, compare the
`content_revision` values of the two manifests.

Before the first deploy, create the `starport-site` environment with required
reviewers and the `CLOUDFLARE_API_TOKEN` and `CLOUDFLARE_ACCOUNT_ID` secrets.
Without these secrets, the `Deploy` job fails and names each missing secret.

### Publish a release

The `Deploy` job starts after a `Release` run that a tag push started
completes with success. It builds the site at the released commit and names
the release from the version tag at that commit.

A `Release` run that a maintainer started by hand deploys nothing. Then start
the `Site` workflow with the tag:

```bash
gh workflow run site.yaml -f ref=v1.4.0
```

### Roll back

Start the `Site` workflow with an earlier release tag:

```bash
gh workflow run site.yaml -f ref=v1.3.0
```

A failed run leaves the last deployment in place. The deploy step runs only
after the build succeeds.
