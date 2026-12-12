#!/bin/sh
set -eu

latest=0
for migration in "$1"/*.up.sql; do
    name=${migration##*/}
    version=$(printf '%s\n' "${name%%_*}" | sed 's/^0*//')
    case "$version" in
        ''|*[!0-9]*) echo "Invalid migration filename: $name" >&2; exit 1 ;;
    esac
    if [ "$version" -gt "$latest" ]; then latest=$version; fi
done
printf '%s\n' "$latest"
