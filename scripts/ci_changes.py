"""Select the CI test scope and the race mode of one CI run.

The CI `changes` job owns this decision. Every other job reads its two
outputs:

- `scope`: `docs`, `console`, or `full`. Only a pull request without the
  `full-ci` label can get `docs` or `console`. A docs scope skips every Go
  test job. A console scope runs the native matrix on ubuntu-24.04 only.
- `race_all`: `true` when the run puts the race detector on every platform
  that supports it. The nightly `schedule` run, a manual `workflow_dispatch`
  run, and a release call with the `race` input do so. Such a run always has
  the full scope.

A path is docs-only when no Go test, Go embed, Go build, or test job reads it.
A path is console-only when it is under `console/`; Go tests read no console
source, and the Build job checks and builds the console on every run. Any
other path, including a path this file does not name, selects the full scope.
"""

import argparse
from pathlib import PurePosixPath
import sys

SCOPES = ("docs", "console", "full")

# Go tests read these documentation files through markdowntest.ReadFile or
# os.ReadFile, relative to the repository root. A change to one of them can
# fail a Go test, so it selects the full scope. scripts/test-ci-changes.py
# scans every Go string literal and fails when a Go file reads a documentation
# path that this list or GO_READ_DOC_TREES does not cover.
GO_READ_DOC_FILES = frozenset({
    "README.md",
    "docs/PERFORMANCE.md",
    "docs/performance-targets-v1.json",
    "docs/site/architecture/recipes.md",
    "docs/site/architecture/targets.md",
    "docs/site/configure/paths.md",
    "docs/site/operate-starport/catalog-updates.md",
    "docs/site/start/keys-and-roles.md",
    "docs/site/start/local-persistent.md",
    "docs/site/start/temporary-development.md",
    "docs/site/storage/backends.md",
    "docs/site/storage/caches.md",
})

# internal/config.ReferenceDirectory: a Go test compares each generated
# reference page with the committed file.
GO_READ_DOC_TREES = ("docs/site/generated/",)

# GitHub reads these files. No job runs them.
GITHUB_TEXT_FILES = frozenset({".github/CODEOWNERS", ".github/pull_request_template.md"})
GITHUB_TEXT_TREES = (".github/ISSUE_TEMPLATE/",)


def is_docs(path):
    """Return whether no Go test job can read this repository path."""
    if path in GO_READ_DOC_FILES or path.startswith(GO_READ_DOC_TREES):
        return False
    if path in GITHUB_TEXT_FILES or path.startswith(GITHUB_TEXT_TREES):
        return True
    # The public website is a separate Next.js project with its own workflow.
    if path.startswith("website/"):
        return True
    # The console build copies docs/ into the embedded documentation site.
    # The Build job runs that build on every scope.
    if path.startswith("docs/"):
        return True
    # A Markdown file at the repository root, such as CHANGELOG.md. A nested
    # Markdown file stays full: skills/starport/SKILL.md is a Go embed.
    return "/" not in path and PurePosixPath(path).suffix == ".md"


def classify_paths(paths):
    """Return the scope of a pull request from its changed paths."""
    if not paths:
        return "full"
    scope = "docs"
    for path in paths:
        if not path or path.startswith("/") or ".." in PurePosixPath(path).parts:
            return "full"
        if is_docs(path):
            continue
        if path.startswith("console/"):
            scope = "console"
            continue
        return "full"
    return scope


def decide(event, input_race, full_ci, paths):
    """Return (scope, race_all) for one run.

    `paths` is None when the changed files are unknown.
    """
    race_all = event in ("schedule", "workflow_dispatch") or input_race == "true"
    if race_all or event != "pull_request" or full_ci == "true" or paths is None:
        return "full", race_all
    return classify_paths(paths), race_all


def read_paths(source):
    """Read the NUL-separated output of `git diff --name-only -z`."""
    return [item.decode("utf-8", "surrogateescape") for item in source.split(b"\0") if item]


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--event", required=True)
    parser.add_argument("--input-race", default="")
    parser.add_argument("--full-ci", default="false")
    parser.add_argument("--paths-file", help="NUL-separated changed paths; omit when they are unknown")
    args = parser.parse_args(argv)
    paths = None
    if args.paths_file:
        with open(args.paths_file, "rb") as source:
            paths = read_paths(source.read())
    scope, race_all = decide(args.event, args.input_race, args.full_ci, paths)
    if scope not in SCOPES:
        raise SystemExit(f"invalid CI scope {scope!r}")
    print(f"scope={scope}")
    print(f"race_all={'true' if race_all else 'false'}")
    if paths is not None:
        print(f"Classified {len(paths)} changed paths as {scope}.", file=sys.stderr)
    return 0


if __name__ == "__main__":
    sys.exit(main())
