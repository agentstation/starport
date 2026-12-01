#!/usr/bin/env bash
# Guards CodeQL suppression comments. On main, the CodeQL workflow dismisses
# each alert that a `codeql[<query-id>]` comment marks, so a comment is a
# dismissal. This gate refuses:
#   - a comment with no reason text after the bracket,
#   - a malformed annotation that the suppression query does not read,
#   - any comment in a file that holds a confirmed real finding,
#   - the legacy `lgtm` forms, which the same query also reads as a
#     suppression.
# The rule is in docs/SECURITY-POSTURE.md ("Code scanning suppressions").
#
# Usage: verify-codeql-suppressions.sh [root]
set -euo pipefail

repository_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
scan_root="${1:-$repository_root}"
scan_root="$(cd "$scan_root" && pwd)"

# Files with a confirmed real finding. A suppression comment here would hide
# it. internal/credentials/encryption.go holds code scanning alert #9.
protected_files=(
	internal/credentials/encryption.go
)

annotation='codeql[[:space:]]*\[[^]]*\]'
legacy='(^|[^[:alnum:]_])lgtm([^[:alnum:]_]|$)'
failures=0

while IFS= read -r match; do
	file="${match%%:*}"
	rest="${match#*:}"
	line_number="${rest%%:*}"
	relative="${file#"$scan_root"/}"
	text="$(printf '%s' "${rest#*:}" | tr '[:upper:]' '[:lower:]')"

	for protected in "${protected_files[@]}"; do
		if [ "$relative" = "$protected" ]; then
			printf 'FAIL %s:%s: no CodeQL suppression is allowed in a file with a real finding\n' \
				"$relative" "$line_number" >&2
			failures=$((failures + 1))
			continue 2
		fi
	done

	if grep -Eq "$legacy" <<<"$text"; then
		printf 'FAIL %s:%s: legacy lgtm suppression; write codeql[<query-id>] <reason>\n' \
			"$relative" "$line_number" >&2
		failures=$((failures + 1))
		continue
	fi

	if ! grep -Eq "$annotation" <<<"$text"; then
		printf 'FAIL %s:%s: malformed CodeQL suppression; write codeql[<query-id>] <reason>\n' \
			"$relative" "$line_number" >&2
		failures=$((failures + 1))
		continue
	fi

	reason="$(sed -E "s/.*${annotation}//" <<<"$text")"
	if ! grep -q '[[:alpha:]]' <<<"$reason"; then
		printf 'FAIL %s:%s: CodeQL suppression has no reason after the bracket\n' \
			"$relative" "$line_number" >&2
		failures=$((failures + 1))
	fi
done < <(find "$scan_root" \
	\( -name .git -o -name .worktrees -o -name node_modules -o -name dist \
	-o -path "$scan_root/scripts/testdata" \) -prune -o \
	-type f \( -name '*.go' -o -name '*.ts' -o -name '*.tsx' -o -name '*.js' \
	-o -name '*.jsx' -o -name '*.mjs' -o -name '*.cjs' -o -name '*.py' \
	-o -name '*.yml' -o -name '*.yaml' \) -print0 |
	xargs -0 grep -HniE "codeql[[:space:]]*\\[|${legacy}" /dev/null || true)

if [ "$failures" -gt 0 ]; then
	printf '%s CodeQL suppression comment(s) break the rule\n' "$failures" >&2
	exit 1
fi

printf 'PASS CodeQL suppression comments carry a reason and avoid real findings\n'
