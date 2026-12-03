#!/usr/bin/env bash
# Release gate for the Starmap pin in go.mod.
# It passes for a tagged version, or for a commit that changes only catalog data after its nearest earlier tag.

set -euo pipefail

module=github.com/agentstation/starmap
repository_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
go_mod=${1:-$repository_root/go.mod}

fail() {
	printf 'FAIL Starmap pin: %s\n' "$1" >&2
	exit 1
}

modfile=$(go mod edit -json "$go_mod")
if jq -e --arg module "$module" '[.Replace[]? | select(.Old.Path == $module)] | length > 0' <<<"$modfile" >/dev/null; then
	fail "go.mod replaces $module"
fi
version=$(jq -er --arg module "$module" '.Require[] | select(.Path == $module) | .Version' <<<"$modfile") ||
	fail "go.mod does not require $module"

# These forms follow the Go pseudo-version rules. The base is the tag the pseudo-version names.
stamp='[0-9]{14}-[0-9a-f]{12}'
if [[ $version =~ ^v[0-9]+\.0\.0-$stamp$ ]]; then
	fail "$version has no earlier tag"
elif [[ $version =~ ^(v[0-9]+\.[0-9]+\.[0-9]+-[^+]*)\.0\.$stamp$ ]]; then
	base=${BASH_REMATCH[1]}
elif [[ $version =~ ^v([0-9]+)\.([0-9]+)\.([1-9][0-9]*)-0\.$stamp$ ]]; then
	base="v${BASH_REMATCH[1]}.${BASH_REMATCH[2]}.$((BASH_REMATCH[3] - 1))"
elif [[ $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
	printf 'PASS Starmap pin: %s is a tagged version\n' "$version"
	exit 0
else
	fail "$version is not a semantic version"
fi

# Download outside the repository so the check cannot edit go.mod or go.sum.
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT
module_dir() {
	(cd "$scratch" && go mod download -json "$module@$1") | jq -er '.Dir'
}
base_dir=$(module_dir "$base") || fail "cannot download the base tag $base"
pinned_dir=$(module_dir "$version") || fail "cannot download $version"

status=0
paths=$("$repository_root/scripts/starmap-catalog-delta.sh" "$base_dir" "$pinned_dir") || status=$?
if [ "$status" -eq 1 ]; then
	printf '%s\n' "$paths" | sed 's/^/  /' >&2
	fail "$version changes paths outside catalog data after $base; tag Starmap and pin the tag"
elif [ "$status" -ne 0 ]; then
	fail "cannot compare $base with $version"
fi
printf 'PASS Starmap pin: %s changes only catalog data after %s\n' "$version" "$base"
