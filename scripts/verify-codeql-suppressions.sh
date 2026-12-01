#!/usr/bin/env bash
# Guards CodeQL suppression comments. On every ref, the CodeQL workflow
# removes each result that a `codeql[<query-id>]` comment marks before the
# upload, so a comment closes its alert in the pull request that adds it.
# This gate refuses:
#   - a comment with no reason text after the bracket,
#   - a malformed annotation that the suppression query does not read,
#   - any suppression in a file that holds a confirmed real finding,
#   - the legacy `lgtm` forms, which the same query also reads as a
#     suppression,
#   - a bare Python `# noqa` comment, which the Python suppression query
#     reads as a suppression of every result on its line. `# noqa: <code>`
#     with a colon is a linter comment and stays allowed.
# It reads `//` and `#` comments alike, so Go, TypeScript, JavaScript,
# Python, and YAML follow one rule.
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
marker="codeql[[:space:]]*\\[|${legacy}"
bare_noqa='#[[:space:]]*noqa([^:]|$)'
failures=0

while IFS= read -r match; do
	file="${match%%:*}"
	rest="${match#*:}"
	line_number="${rest%%:*}"
	relative="${file#"$scan_root"/}"
	text="$(printf '%s' "${rest#*:}" | tr '[:upper:]' '[:lower:]')"

	noqa=false
	if [[ "$relative" == *.py ]] && grep -Eq "$bare_noqa" <<<"$text"; then
		noqa=true
	elif ! grep -Eq "$marker" <<<"$text"; then
		continue
	fi

	for protected in "${protected_files[@]}"; do
		if [ "$relative" = "$protected" ]; then
			printf 'FAIL %s:%s: no CodeQL suppression is allowed in a file with a real finding\n' \
				"$relative" "$line_number" >&2
			failures=$((failures + 1))
			continue 2
		fi
	done

	if [ "$noqa" = true ]; then
		printf 'FAIL %s:%s: bare noqa suppresses every CodeQL result on its line; write noqa: <code>\n' \
			"$relative" "$line_number" >&2
		failures=$((failures + 1))
		continue
	fi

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
	xargs -0 grep -HniE "${marker}|noqa" /dev/null || true)

if [ "$failures" -gt 0 ]; then
	printf '%s CodeQL suppression comment(s) break the rule\n' "$failures" >&2
	exit 1
fi

printf 'PASS CodeQL suppression comments carry a reason and avoid real findings\n'
