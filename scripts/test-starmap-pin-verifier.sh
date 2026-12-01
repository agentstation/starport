#!/usr/bin/env bash
# Tests verify-starmap-pin.sh against fixture Starmap modules served from a file proxy.

set -euo pipefail

repository_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
temporary_parent="${TMPDIR:-/tmp}"
temporary_parent="${temporary_parent%/}"
test_root="$(mktemp -d "$temporary_parent/starport-starmap-pin.XXXXXX")"
cleanup() {
	case "$test_root" in
		"$temporary_parent"/starport-starmap-pin.*) chmod -R u+w "$test_root" 2>/dev/null || true; rm -rf "$test_root" ;;
		*) printf 'refusing to remove unexpected test path: %s\n' "$test_root" >&2 ;;
	esac
}
trap cleanup EXIT

module=github.com/agentstation/starmap
proxy="$test_root/proxy/$module/@v"
mkdir -p "$proxy" "$test_root/consumer"

# The go command reads only the fixture proxy and a private module cache. GOENV=off ignores user settings.
export GOENV=off GOPROXY="file://$test_root/proxy" GOMODCACHE="$test_root/modcache" GOFLAGS=-modcacherw
export GOSUMDB=off GOPRIVATE= GONOPROXY= GONOSUMDB= GOINSECURE= GOWORK=off GOTOOLCHAIN=local

# publish copies a module tree into the fixture proxy at one version.
publish() {
	local version=$1 tree=$2
	cp "$tree/go.mod" "$proxy/$version.mod"
	printf '{"Version":"%s","Time":"2026-01-01T00:00:00Z"}\n' "$version" >"$proxy/$version.info"
	python3 -I - "$tree" "$proxy/$version.zip" "$module@$version" <<'PY'
import os, sys, zipfile
tree, target, prefix = sys.argv[1:]
with zipfile.ZipFile(target, "w") as archive:
    for directory, _, names in os.walk(tree):
        for name in sorted(names):
            path = os.path.join(directory, name)
            archive.write(path, prefix + "/" + os.path.relpath(path, tree))
PY
	printf '%s\n' "$version" >>"$proxy/list"
}

# variant copies the base tree and applies one shell edit inside it.
variant() {
	local name=$1 edit=$2
	cp -R "$test_root/tree/base" "$test_root/tree/$name"
	(cd "$test_root/tree/$name" && eval "$edit")
}

mkdir -p "$test_root/tree/base/internal/embedded/catalog"
printf 'module %s\n\ngo 1.21\n' "$module" >"$test_root/tree/base/go.mod"
printf 'package starmap\n' >"$test_root/tree/base/starmap.go"
printf 'package starmap\n' >"$test_root/tree/base/removed.go"
printf '{"generation":1}\n' >"$test_root/tree/base/internal/embedded/catalog/catalog.json"

variant catalog 'printf "{\"generation\":2}\n" >internal/embedded/catalog/catalog.json; printf "{}\n" >internal/embedded/catalog/added.json'
variant code 'printf "package starmap\n\nconst changed = true\n" >starmap.go'
variant gomod 'printf "\nrequire example.com/dependency v1.0.0\n" >>go.mod'
variant added 'printf "package starmap\n" >added.go'
variant removed 'rm removed.go'

publish v0.1.0 "$test_root/tree/base"
publish v0.2.0-rc.1 "$test_root/tree/base"
publish v0.1.1-0.20260101000000-aaaaaaaaaaaa "$test_root/tree/catalog"
publish v0.1.1-0.20260102000000-bbbbbbbbbbbb "$test_root/tree/code"
publish v0.1.1-0.20260103000000-cccccccccccc "$test_root/tree/gomod"
publish v0.1.1-0.20260104000000-dddddddddddd "$test_root/tree/added"
publish v0.1.1-0.20260105000000-eeeeeeeeeeee "$test_root/tree/removed"
publish v0.2.0-rc.1.0.20260106000000-ffffffffffff "$test_root/tree/catalog"
publish v0.3.1-0.20260107000000-abcdefabcdef "$test_root/tree/catalog"

passed=0
# check writes a consumer go.mod, runs the gate, and compares the result and the named path.
check() {
	local name=$1 expected=$2 version=$3 path=${4:-} extra=${5:-}
	printf 'module example.com/consumer\n\ngo 1.21\n\nrequire %s %s\n%s' "$module" "$version" "$extra" >"$test_root/consumer/go.mod"
	local output status=0
	output=$(bash "$repository_root/scripts/verify-starmap-pin.sh" "$test_root/consumer/go.mod" 2>&1) || status=$?
	if [ "$expected" = pass ] && [ "$status" -ne 0 ]; then
		printf 'FAIL %s: the gate refused a valid pin\n%s\n' "$name" "$output" >&2
		exit 1
	fi
	if [ "$expected" = fail ] && [ "$status" -eq 0 ]; then
		printf 'FAIL %s: the gate accepted an invalid pin\n%s\n' "$name" "$output" >&2
		exit 1
	fi
	if [ -n "$path" ] && ! grep -Fxq "  $path" <<<"$output"; then
		printf 'FAIL %s: the gate did not name %s\n%s\n' "$name" "$path" "$output" >&2
		exit 1
	fi
	if [ -e "$test_root/consumer/go.sum" ]; then
		printf 'FAIL %s: the gate wrote go.sum\n' "$name" >&2
		exit 1
	fi
	passed=$((passed + 1))
}

check 'tagged pin' pass v0.2.0
check 'release candidate tag' pass v0.2.0-rc.1
check 'catalog-only delta' pass v0.1.1-0.20260101000000-aaaaaaaaaaaa
check 'catalog-only delta after a pre-release tag' pass v0.2.0-rc.1.0.20260106000000-ffffffffffff
check 'code change' fail v0.1.1-0.20260102000000-bbbbbbbbbbbb starmap.go
check 'go.mod change' fail v0.1.1-0.20260103000000-cccccccccccc go.mod
check 'file only in the pin' fail v0.1.1-0.20260104000000-dddddddddddd added.go
check 'file only in the base' fail v0.1.1-0.20260105000000-eeeeeeeeeeee removed.go
check 'no earlier tag' fail v0.0.0-20260101000000-aaaaaaaaaaaa
check 'missing base tag' fail v0.3.1-0.20260107000000-abcdefabcdef
check 'replaced module' fail v0.2.0 '' "replace $module => ../starmap
"

# The delta script owns the catalog data paths, so test it on its own once.
if ! bash "$repository_root/scripts/starmap-catalog-delta.sh" "$test_root/tree/base" "$test_root/tree/catalog" >/dev/null; then
	printf 'FAIL delta: a catalog-only tree change was refused\n' >&2
	exit 1
fi
delta_status=0
delta=$(bash "$repository_root/scripts/starmap-catalog-delta.sh" "$test_root/tree/base" "$test_root/tree/code") || delta_status=$?
if [ "$delta_status" -ne 1 ] || [ "$delta" != starmap.go ]; then
	printf 'FAIL delta: expected only starmap.go with status 1, got %s (%s)\n' "$delta" "$delta_status" >&2
	exit 1
fi
passed=$((passed + 2))

printf 'PASS Starmap pin verifier: %s cases\n' "$passed"
