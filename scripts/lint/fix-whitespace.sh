#!/bin/sh
# Strip trailing spaces and tabs from every line, in place. Replaces the
# trailing-whitespace hook from the Python pre-commit-hooks package.
#
# Usage: sh scripts/lint/fix-whitespace.sh [FILE...]
# With no arguments every tracked file is checked. CRLF files keep their CRLF
# line endings. Modified files are reported as "fixed: <file>".
set -eu

if script_dir=$(dirname "$0"); then
	:
else
	exit
fi
cd "$script_dir/../.."

if [ "$#" -eq 0 ]; then
	if list=$(mktemp); then
		:
	else
		exit
	fi
	git ls-files >"$list" || {
		rc=$?
		rm -f "$list"
		exit "$rc"
	}
	set --
	while IFS= read -r f; do
		set -- "$@" "$f"
	done <"$list"
	rm -f "$list"
fi

for f in "$@"; do
	[ -f "$f" ] || continue
	# Skip binary and empty files: grep -I refuses binary, empty has no match.
	grep -Iq . "$f" 2>/dev/null || continue

	if tmp=$(mktemp); then
		:
	else
		exit
	fi
	# A trailing CR stays part of $0 so CRLF files are not rewritten to LF.
	awk 'BEGIN { ORS = "\n" }
		{
			cr = ""
			if (sub(/\r$/, "")) cr = "\r"
			sub(/[ \t]+$/, "")
			print $0 cr
		}' "$f" >"$tmp"

	if ! cmp -s "$f" "$tmp"; then
		cat "$tmp" >"$f"
		echo "fixed: $f"
	fi
	rm -f "$tmp"
done

exit 0
