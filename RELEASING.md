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
the build. Its `Race Gate` job runs the complete CI workflow at the tag with
the race detector on every platform that supports it, because a push to
`main` runs no race detector. `Assemble, Verify, and Publish` starts only
after both gates pass. The race gate takes about as long as the nightly CI
run. The gate accepts only a tag in the form `vMAJOR.MINOR.PATCH` or
`vMAJOR.MINOR.PATCH-rc.N`. The tag must point at the current head of
`origin/main`, and the checkout must be clean.

Choose a version that has no tag yet. Fetch `origin`, then tag the head of
`origin/main` and push the tag:

```bash
git fetch origin
VERSION=vX.Y.Z
git tag "$VERSION" origin/main
git push origin "$VERSION"
```

Replace `vX.Y.Z` with the new version. To see the existing tags, run
`git tag --list 'v*'`.

The `Site` deploy after a release reads the release name from the version tag
at the released commit. If that commit has more than one version tag, the
deploy fails. Then start the `Site` workflow by hand with the new tag (see
[Publish a release](#publish-a-release)).

### Recover a failed release

Manual recovery republishes the distribution that a failed tag run built. It
does not rebuild the release. Use it only when all these conditions are true:

- The failed `Release` run started from the tag push, and its
  `Assemble, Verify, and Publish` job failed after it pushed the container
  image. Only then does the `release-dist` artifact contain a container
  digest. A run that failed earlier, for example in the `Release Gate` or
  `Race Gate` job, leaves no usable artifact. If a `Race Gate` job failed
  because no runner started, rerun the failed jobs of that `Release` run. Then fix the cause and cut a new version. If
  `main` did not move, the new tag is a second version tag on the same
  commit, and you must start the site deploy by hand.
- The artifact is less than seven days old. The workflow keeps it for seven
  days only.
- The artifact contains `metadata.json` with the tag, version, and commit of
  the release, and `container-digest.txt` with the container image digest.
- The tag still points at the head of `origin/main`, and the failed run was
  built from that same commit.
- GitHub has exactly one release for the tag. That release is a draft that is
  not immutable, or a published release that is immutable.

Start the workflow by hand with two required inputs: `tag`, the existing
release tag, and `source_run_id`, the ID of the failed `Release` run:

```bash
gh workflow run release.yaml -f tag="$VERSION" -f source_run_id="$FAILED_RUN_ID"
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
gh workflow run site.yaml -f ref="$VERSION"
```

### Roll back

Start the `Site` workflow with an earlier release tag:

```bash
gh workflow run site.yaml -f ref="$PREVIOUS_VERSION"
```

Set `PREVIOUS_VERSION` to the earlier tag, for example `v1.4.1`.

A failed run leaves the last deployment in place. The deploy step runs only
after the build succeeds.
