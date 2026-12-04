#!/usr/bin/env bash

set -euo pipefail

repository_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
passed=0
failed=0

pass() {
	printf 'PASS %s\n' "$1"
	passed=$((passed + 1))
}

fail() {
	printf 'FAIL %s\n' "$1" >&2
	failed=$((failed + 1))
}

require_file() {
	if [ -f "$repository_root/$1" ]; then
		pass "$1 exists"
	else
		fail "$1 is missing"
	fi
}

require_file .goreleaser.yaml
require_file .github/workflows/release.yaml
require_file .env.example
require_file SECURITY.md

if [ ! -e "$repository_root/docs/PLAN.md" ]; then
	pass 'stale docs/PLAN.md is absent'
else
	fail 'stale docs/PLAN.md remains'
fi

if ! grep -q 'The active v1 plan and its proof files' "$repository_root/docs/ARCHITECTURE.md"; then
	pass 'architecture has no stale active-plan claim'
else
	fail 'architecture retains the stale active-plan claim'
fi

if ! grep -q '^Status: pre-release' "$repository_root/README.md"; then
	pass 'README has no pre-release status'
else
	fail 'README retains pre-release status'
fi

unpinned_actions="$({ grep -hE '^[[:space:]]*uses:' "$repository_root"/.github/workflows/*.yml "$repository_root"/.github/workflows/*.yaml 2>/dev/null || true; } | grep -vE 'uses:[[:space:]]+\./|uses:[[:space:]]+[^@[:space:]]+@[0-9a-f]{40}[[:space:]]*#[[:space:]]*\S+' || true)"
if [ -z "$unpinned_actions" ]; then
	pass 'workflow actions use reviewed commit pins'
else
	fail 'workflow actions include mutable or undocumented references'
fi

if grep -Eq '^\s*github.com/agentstation/starmap v[0-9]+\.[0-9]+\.[0-9]+([-.][^[:space:]]+)?$' "$repository_root/go.mod" && ! grep -Eq '^replace[[:space:]]|^replace[[:space:]]*\(' "$repository_root/go.mod"; then
	pass 'Starport uses a published Starmap version without replacement'
else
	fail 'Starmap dependency is not the approved published version'
fi

if grep -q 'smoke_openrouter_python.py' "$repository_root/scripts/smoke-openrouter-sdks.sh" &&
	grep -q 'smoke_openrouter_typescript.mjs' "$repository_root/scripts/smoke-openrouter-sdks.sh" &&
	grep -q 'smoke_openrouter_go' "$repository_root/scripts/smoke-openrouter-sdks.sh" &&
	! grep -q 'UNVERIFIED' "$repository_root/scripts/smoke-openrouter-sdks.sh"; then
	pass 'release smoke requires all official OpenRouter SDKs'
else
	fail 'release smoke does not require all official OpenRouter SDKs'
fi

if grep -q 'scripts/verify-v1-release.sh' "$repository_root/.github/workflows/ci.yml"; then
	pass 'CI invokes the v1 release verifier'
else
	fail 'CI does not invoke the v1 release verifier'
fi

if grep -q 'syft-version: v1\.51\.0' "$repository_root/.github/workflows/ci.yml" &&
	grep -q 'SYFT_VERSION: v1\.51\.0' "$repository_root/.github/workflows/release.yaml"; then
	pass 'CI and release publication use the reviewed Syft version'
else
	fail 'CI and release publication do not use the same reviewed Syft version'
fi

if ruby -ryaml - "$repository_root/.goreleaser.yaml" <<'RUBY'
config = YAML.safe_load(File.read(ARGV.fetch(0)))
build = config.fetch("builds").find { |item| item["id"] == "starport" }
expected = %w[darwin/arm64 linux/amd64 linux/arm64 windows/amd64 windows/arm64]
targets = build.fetch("goos").product(build.fetch("goarch")).reject do |os, arch|
  build.fetch("ignore", []).any? { |rule| rule["goos"] == os && rule["goarch"] == arch }
end.map { |pair| pair.join("/") }.sort
abort "release target matrix differs from the supported targets" unless targets == expected
RUBY
then
	pass 'release configuration covers the v1 platform matrix'
else
	fail 'release configuration does not cover the v1 platform matrix'
fi

# A push to main runs no race detector, so each release tag must pass the
# complete CI with race before publication.
if ruby -ryaml - "$repository_root/.github/workflows/ci.yml" "$repository_root/.github/workflows/release.yaml" <<'RUBY'
ci = YAML.safe_load(File.read(ARGV.fetch(0)))
release = YAML.safe_load(File.read(ARGV.fetch(1)))
# YAML 1.1 reads the key "on" as true.
race = (ci["on"] || ci[true] || {}).dig("workflow_call", "inputs", "race")
abort "CI has no boolean race input that defaults to false" unless race && race["type"] == "boolean" && race["default"] == false
jobs = release.fetch("jobs")
gates = jobs.select { |_, job| job["uses"] == "./.github/workflows/ci.yml" && job.dig("with", "race") == true }
abort "release has no CI call with race" unless gates.size == 1
name, gate = gates.first
abort "the race gate does not run on a tag push" unless gate["if"] == "github.event_name == 'push'"
abort "the race gate passes secrets" if gate.key?("secrets")
permissions = gate["permissions"]
abort "the race gate token is not read-only" unless permissions.is_a?(Hash) && !permissions.empty? && permissions.values.all?("read")
publish = jobs.values.find { |job| job["name"] == "Assemble, Verify, and Publish" }
abort "publication does not need the release and race gates" unless publish && (["test", name] - Array(publish["needs"])).empty?
RUBY
then
	pass 'each release tag passes the complete CI with race before publication'
else
	fail 'a release tag can publish without the complete CI race gate'
fi

if grep -Eq 'main\.buildTime=\{\{[[:space:]]*\.CommitDate[[:space:]]*\}\}' \
	"$repository_root/.goreleaser.yaml"; then
	pass 'release binaries use reproducible commit-time metadata'
else
	fail 'release binaries use per-run or missing build-time metadata'
fi

if grep -Eq '^[[:space:]]*-[[:space:]]+-buildvcs=true$' \
	"$repository_root/.goreleaser.yaml"; then
	pass 'release binaries preserve Go VCS provenance'
else
	fail 'release binaries omit Go VCS provenance'
fi

if [ -f "$repository_root/.github/workflows/release.yaml" ] &&
	grep -q 'Verify draft release assets before publication' "$repository_root/.github/workflows/release.yaml" &&
	grep -q 'attest-build-provenance' "$repository_root/.github/workflows/release.yaml" &&
	grep -q 'immutable' "$repository_root/.github/workflows/release.yaml"; then
	pass 'release workflow verifies provenance before immutable publication'
else
	fail 'release workflow lacks the draft verification and provenance contract'
fi

printf 'Summary: %s passed, %s failed\n' "$passed" "$failed"
test "$failed" -eq 0
