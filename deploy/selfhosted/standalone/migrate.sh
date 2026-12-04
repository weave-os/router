#!/bin/sh
set -eu

# This runner is for the bundle's Postgres service, with a fixed URL and the
# password in PGPASSWORD. Don't echo connection strings or the environment.
expected=$(cat /bundle/schema-version)
fail() { echo "Migration guard: $*" >&2; exit 1; }
check() {
    PGOPTIONS='-c default_transaction_read_only=on' \
        psql -XqAt --set=ON_ERROR_STOP=1 --dbname="$DATABASE_URL" --command="$1"
}

# Read-only: check extension availability and fail before DDL if an extension
# was already installed in a different schema from what migration 0113 needs.
[ "$(check "SELECT EXISTS (SELECT FROM pg_available_extensions WHERE name = 'btree_gist')")" = t ] ||
    fail 'Postgres does not provide btree_gist'
extension_schema=$(check "SELECT nspname FROM pg_extension JOIN pg_namespace ON pg_namespace.oid = extnamespace WHERE extname = 'btree_gist'")
[ -z "$extension_schema" ] || [ "$extension_schema" = router ] ||
    fail 'btree_gist is installed outside the router schema'

check_version() {
    # psql does not evaluate conditional SQL table references lazily.
    metadata=$(check "SELECT to_regclass('router.schema_migrations') IS NOT NULL") || return 1
    if [ "$metadata" = t ]; then
        check 'SELECT version, dirty FROM router.schema_migrations ORDER BY version'
    fi
}

state=$(check_version)
if [ -n "$state" ]; then
    version=${state%|*}
    case "$version" in
        ''|*[!0-9]*) fail 'invalid or ambiguous schema_migrations version' ;;
    esac
    [ "${state##*|}" = f ] || fail 'schema_migrations is dirty; restore a known-good backup'
    [ "$version" -le "$expected" ] || fail "database schema $version is newer than bundle schema $expected"
else
    [ "$(check "SELECT EXISTS (SELECT FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'router' AND c.relkind IN ('r','p') AND c.relname <> 'schema_migrations')")" = f ] ||
        fail 'existing router tables have no migration version; do not adopt this database'
fi

printf 'Read-only migration preflight passed; bundle schema %s\n' "$expected"
/bundle/router-initdb
migrate -path=/migrations -database="$DATABASE_URL&search_path=router" up
[ "$(check_version)" = "$expected|f" ] || fail "migration did not reach clean schema $expected"
[ "$(check "SELECT EXISTS (SELECT FROM pg_extension JOIN pg_namespace ON pg_namespace.oid = extnamespace WHERE extname = 'btree_gist' AND nspname = 'router')")" = t ] ||
    fail 'btree_gist was not installed in the router schema'
printf 'Router schema %s and btree_gist verified\n' "$expected"
