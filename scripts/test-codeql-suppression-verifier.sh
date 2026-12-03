#!/usr/bin/env bash
set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
fixtures="$root/scripts/testdata/codeql-suppressions"
verifier="$root/scripts/verify-codeql-suppressions.sh"

bash "$verifier" "$fixtures/valid" >/dev/null

for case_name in missing-reason malformed protected-file legacy-lgtm \
	py-missing-reason py-malformed py-legacy-lgtm py-bare-noqa; do
	if bash "$verifier" "$fixtures/$case_name" >/dev/null 2>&1; then
		printf 'FAIL CodeQL suppression verifier accepted %s\n' "$case_name" >&2
		exit 1
	fi
done

printf 'PASS CodeQL suppression verifier edge cases\n'
