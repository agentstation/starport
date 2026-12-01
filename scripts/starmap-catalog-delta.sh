#!/usr/bin/env bash
# Compares two extracted Starmap module trees.
# It prints each changed path outside the catalog data paths and exits 1 when one exists.

set -euo pipefail

# A catalog promotion changes only these module paths.
catalog_data_paths=(
	internal/embedded/catalog/
)

if [ "$#" -ne 2 ] || [ ! -d "$1" ] || [ ! -d "$2" ]; then
	printf 'usage: %s <base-module-dir> <pinned-module-dir>\n' "$0" >&2
	exit 2
fi
base=$1
pinned=$2

catalog_data_path() {
	local prefix
	for prefix in "${catalog_data_paths[@]}"; do
		case "$1" in "$prefix"*) return 0 ;; esac
	done
	return 1
}

found=0
while IFS= read -r path; do
	if [ -f "$base/$path" ] && [ -f "$pinned/$path" ] && cmp -s "$base/$path" "$pinned/$path"; then
		continue
	fi
	if ! catalog_data_path "$path"; then
		printf '%s\n' "$path"
		found=1
	fi
done < <({
	(cd "$base" && find . -type f)
	(cd "$pinned" && find . -type f)
} | sed 's|^\./||' | LC_ALL=C sort -u)

exit "$found"
