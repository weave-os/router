#!/usr/bin/env bash
# Exercise an unpacked release on a disposable Compose project without inference.
set -euo pipefail

# Host exports otherwise override the test's env file and loopback defaults.
unset ROUTER_POSTGRES_PASSWORD ROUTER_ADMIN_PASSWORD EXTERNAL_KEY_ENCRYPTION_KEY
unset ROUTER_BIND_ADDRESS ROUTER_PORT ROUTER_COOKIE_INSECURE ROUTER_MEM_LIMIT
unset ANTHROPIC_API_KEY OPENAI_API_KEY GOOGLE_API_KEY OPENROUTER_API_KEY XAI_API_KEY FIREWORKS_API_KEY TOGETHER_API_KEY

bundle=$1
scratch=${RUNNER_TEMP:-${TMPDIR:?set TMPDIR to a scratch directory}}
work=$(mktemp -d "$scratch/router-standalone-smoke.XXXXXX")
project="router-smoke-$(openssl rand -hex 8)"
compose=(docker compose -p "$project" --env-file "$work/env" -f "$bundle/docker-compose.yml")
cleanup() {
    if [[ -f "$work/env" ]]; then
        "${compose[@]}" down --volumes --remove-orphans >/dev/null || true
    fi
    rm -rf "$work"
}
trap cleanup EXIT
umask 077
password=$(openssl rand -hex 32)
# AesGcmKey protobuf: field 3 is a length-delimited, 32-byte AES key.
key=$( { printf '\032\040'; openssl rand 32; } | openssl base64 -A )
keyset=$(jq -cn --arg key "$key" '{primaryKeyId:1,key:[{keyData:{typeUrl:"type.googleapis.com/google.crypto.tink.AesGcmKey",value:$key,keyMaterialType:"SYMMETRIC"},status:"ENABLED",keyId:1,outputPrefixType:"TINK"}]}')
printf 'ROUTER_POSTGRES_PASSWORD=%s\nROUTER_ADMIN_PASSWORD=%s\nEXTERNAL_KEY_ENCRYPTION_KEY=%s\nROUTER_PORT=0\nROUTER_COOKIE_INSECURE=true\n' \
    "$(openssl rand -hex 32)" "$password" "$keyset" > "$work/env"
unset key keyset

"${compose[@]}" config --quiet
"${compose[@]}" config --images | sort > "$work/compose-images"
jq -er '.images[]' "$bundle/manifest.json" | sort > "$work/manifest-images"
diff -u "$work/manifest-images" "$work/compose-images"
if ! "${compose[@]}" up -d --wait --wait-timeout 180 --pull "${SMOKE_PULL_POLICY:-missing}"; then
    "${compose[@]}" logs --no-color >&2
    exit 1
fi
base="http://$("${compose[@]}" port router 8080)"
curl -fsS --retry 15 --retry-all-errors --retry-delay 1 --max-time 10 "$base/readyz" >/dev/null
schema=$(jq -er '.router_schema_version' "$bundle/manifest.json")
curl -fsS "$base/v1/version" | jq -e --argjson schema "$schema" '.router_schema_version == $schema' >/dev/null
curl -fsSL "$base/ui" >/dev/null
jq -cn --arg password "$password" '{password:$password}' |
    curl -fsS -c "$work/cookie" -H 'Content-Type: application/json' --data-binary @- "$base/admin/v1/auth/login" >/dev/null
curl -fsS -b "$work/cookie" -H 'Content-Type: application/json' --data '{"name":"standalone smoke"}' \
    "$base/admin/v1/keys" | jq -er '.token' > "$work/token"
printf 'header = "Authorization: Bearer %s"\n' "$(cat "$work/token")" |
    curl -fsS -K - "$base/validate" | jq -e '.valid' >/dev/null
printf 'Standalone readiness, schema %s, dashboard login and first key verified\n' "$schema"

# Only this disposable project gets deliberately incompatible version rows.
"${compose[@]}" stop router >/dev/null
"${compose[@]}" run --rm --no-deps --pull never migrate >/dev/null
sql() { "${compose[@]}" exec -T postgres psql -XqAt -v ON_ERROR_STOP=1 -U router -d router -c "$1"; }
expect_rejection() {
    local message=$1 state=$2
    if "${compose[@]}" run --rm --no-deps --pull never migrate > "$work/guard-log" 2>&1; then
        echo 'Migration guard accepted incompatible schema metadata' >&2
        exit 1
    fi
    grep -Fq "$message" "$work/guard-log"
    [[ $(sql 'SELECT version, dirty FROM router.schema_migrations') == "$state" ]]
}
sql 'UPDATE router.schema_migrations SET dirty = true'
expect_rejection 'schema_migrations is dirty' "$schema|t"
newer=$((schema + 1))
sql "UPDATE router.schema_migrations SET version = $newer, dirty = false"
expect_rejection "database schema $newer is newer" "$newer|f"
echo 'Clean schema rerun and non-mutating dirty/newer schema rejections verified'
