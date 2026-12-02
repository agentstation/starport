#!/usr/bin/env bash
# Decides if a Starmap catalog sync needs human review and prints its pull request body.
# It exits 0 for a catalog-only delta, 1 when a human must review, and 2 on error.

set -euo pipefail

# The merge step finds this marker in the body and keeps auto-merge off.
review_marker='<!-- starmap-code-change -->'
# The body lists at most this many paths so it stays below the GitHub size limit.
path_limit=200

if [ "$#" -ne 4 ]; then
	printf 'usage: %s <current-module-dir> <promoted-module-dir> <version> <generation>\n' "$0" >&2
	exit 2
fi
version=$3
generation=$4

status=0
paths=$("$(dirname "${BASH_SOURCE[0]}")/starmap-catalog-delta.sh" "$1" "$2") || status=$?
if [ "$status" -gt 1 ]; then
	printf 'The Starmap module trees could not be compared.\n' >&2
	exit 2
fi

printf 'Pin Starmap %s with verified catalog generation %s.\n' "$version" "$generation"
if [ "$status" -eq 0 ]; then
	exit 0
fi

count=$(printf '%s\n' "$paths" | wc -l | tr -d ' ')
printf '\n%s\n' "$review_marker"
printf 'Changed paths outside catalog data: %s. Auto-merge is off. Review these paths before you merge:\n\n' "$count"
printf '```text\n'
printf '%s\n' "$paths" | sed -n "1,${path_limit}p"
printf '```\n'
if [ "$count" -gt "$path_limit" ]; then
	printf '\nThe list shows the first %s paths.\n' "$path_limit"
fi
exit 1
