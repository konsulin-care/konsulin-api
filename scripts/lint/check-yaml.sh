#!/bin/sh
# Validate YAML files by parsing them with yq. Replaces the check-yaml hook
# from the Python pre-commit-hooks package. yq accepts custom tags (for
# example Ansible's !vault), so the old --unsafe escape hatch is not needed.
#
# Usage: sh scripts/lint/check-yaml.sh [FILE...]
# With no arguments every tracked YAML file is checked. Non-YAML arguments are
# ignored. Exits 1 listing every file that fails to parse.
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
	git ls-files '*.yml' '*.yaml' >"$list" || {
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

failed=0
for f in "$@"; do
	case "$f" in
	*.yml | *.yaml) ;;
	*) continue ;;
	esac
	[ -f "$f" ] || continue
	if ! yq e '.' "$f" >/dev/null 2>&1; then
		if [ "$failed" -eq 0 ]; then
			echo "invalid YAML:" >&2
		fi
		echo "  $f" >&2
		failed=1
	fi
done

exit "$failed"
