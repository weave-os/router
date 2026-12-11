#!/usr/bin/env bash
# Offline status regressions exercise the full CLI with synthetic config only.
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
installer="${INSTALLER:-$script_dir/../install.sh}"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/bin"

cat >"$work/bin/curl" <<'CURL'
#!/usr/bin/env bash
set -euo pipefail
out="" url="" method=GET
while [ "$#" -gt 0 ]; do
  case "$1" in
    -o) out="$2"; shift 2 ;;
    -X) method="$2"; shift 2 ;;
    -H|--header|-w|--max-time) shift 2 ;;
    http*) url="$1"; shift ;;
    *) shift ;;
  esac
done
printf '%s %s\n' "$method" "$url" >>"$REQUEST_LOG"
case "$method $url" in
  'GET https://router.example.test/validate')
    printf '{}' >"$out"
    printf '%s' "${VALIDATE_STATUS:-200}"
    ;;
  'GET https://router.example.test/validate/funding/messages')
    case "${FUNDING_STATUS:-200}" in
      402) printf '{"error":"insufficient_credits","message":"Your organization'"'"'s prepaid credits are depleted.","providers_url":"https://dashboard.example.test/providers"}' >"$out" ;;
      *) printf '{"servable":true}' >"$out" ;;
    esac
    printf '%s' "${FUNDING_STATUS:-200}"
    ;;
  'GET https://proxy.example.test/validate')
    printf '{}' >"$out"
    printf '401'
    ;;
  'GET https://router.example.test/v1/subscriptions/accounts'|'GET https://proxy.example.test/v1/subscriptions/accounts')
    printf '[]' >"$out"
    printf '200'
    ;;
  *) exit 22 ;;
esac
CURL
chmod +x "$work/bin/curl"
export PATH="$work/bin:$PATH" NO_COLOR=1
export REQUEST_LOG="$work/requests.log"
unset WEAVE_ROUTER_KEY

failures=0
assert_contains() {
  if [[ "$2" == *"$3"* ]]; then
    printf 'PASS: %s\n' "$1"
  else
    printf 'FAIL: %s\nExpected: %s\nOutput: %s\n' "$1" "$3" "$2" >&2
    failures=$((failures + 1))
  fi
}

assert_not_contains() {
  if [[ "$2" == *"$3"* ]]; then
    printf 'FAIL: %s\nUnexpected: %s\nOutput: %s\n' "$1" "$3" "$2" >&2
    failures=$((failures + 1))
  else
    printf 'PASS: %s\n' "$1"
  fi
}

run_status() {
  local config_root="$1" scope="$2"
  shift 2
  if [ "$scope" = project ]; then
    (cd "$config_root" && bash "$installer" status --claude --scope project --quiet --non-interactive "$@") 2>&1
  else
    bash "$installer" status --claude --dir "$config_root" --quiet --non-interactive "$@" 2>&1
  fi
}

funding_root="$work/funding"
mkdir -p "$funding_root/.claude"
printf '%s\n' '{"env":{"ANTHROPIC_BASE_URL":"https://router.example.test","ANTHROPIC_CUSTOM_HEADERS":"X-Weave-Router-Key: rk_synthetic_status_1234"}}' >"$funding_root/.claude/settings.json"
funding_output="$(FUNDING_STATUS=402 run_status "$funding_root" user)"
assert_contains "unfunded key is not reported ready" "$funding_output" 'accepted, but requests will be refused'
assert_contains "unfunded key shows the router's refusal" "$funding_output" "prepaid credits are depleted"
assert_contains "unfunded key links to Providers" "$funding_output" 'https://dashboard.example.test/providers'
assert_not_contains "unfunded key is not reported servable" "$funding_output" 'requests can be served'

for scope in user project; do
  config_root="$work/$scope"
  mkdir -p "$config_root/.claude"
  if [ "$scope" = project ]; then git -C "$config_root" init -q; fi
  cat >"$config_root/.claude/.weave-parked.json" <<'JSON'
{"env":{"ANTHROPIC_BASE_URL":"https://router.example.test","ANTHROPIC_CUSTOM_HEADERS":"X-Weave-Router-Key: rk_synthetic_status_1234"}}
JSON
  if [ "$scope" = project ]; then
    printf '%s\n' '{"env":{"ANTHROPIC_BASE_URL":"https://router.example.test"}}' >"$config_root/.claude/settings.json"
    printf '%s\n' '{"env":{"ANTHROPIC_BASE_URL":"https://api.anthropic.com"}}' >"$config_root/.claude/settings.local.json"
  else
    printf '%s\n' '{"env":{}}' >"$config_root/.claude/settings.json"
  fi

  before="$(find "$config_root/.claude" -type f -exec cksum {} \; | sort)"
  status_output="$(run_status "$config_root" "$scope")"
  assert_contains "$scope parked install reports off" "$status_output" 'Claude Code  off'
  assert_not_contains "$scope parked install does not report active routing" "$status_output" 'Claude Code  on'
  assert_contains "$scope status can authenticate while off" "$status_output" 'accepted'
  assert_contains "$scope status dry-runs the funding gate" "$status_output" 'requests can be served (dry run, nothing sent)'
  assert_not_contains "$scope status no longer stops at authentication" "$status_output" 'inference not checked'
  assert_contains "$scope status identifies settings being inspected" "$status_output" "$config_root/.claude"
  assert_contains "$scope status explains running-session limitation" "$status_output" 'Restart Claude Code'
  after="$(find "$config_root/.claude" -type f -exec cksum {} \; | sort)"
  if [ "$before" != "$after" ]; then
    printf 'FAIL: status modified %s config\n' "$scope" >&2
    failures=$((failures + 1))
  fi
done

config_root="$work/user"
mv "$config_root/.claude/.weave-parked.json" "$config_root/.claude/settings.json"
status_output="$(run_status "$config_root" user)"
assert_contains 'active user config reports on' "$status_output" 'Claude Code  on'
cp "$config_root/.claude/settings.json" "$config_root/.claude/.weave-parked.json"
status_output="$(run_status "$config_root" user)"
assert_contains 'stale parked file cannot override active user settings' "$status_output" 'Claude Code  on'
mv "$config_root/.claude/.weave-parked.json" "$config_root/saved-router.json"

status_output="$(VALIDATE_STATUS=401 run_status "$config_root" user)"
assert_contains 'invalid key is reported separately from config state' "$status_output" 'rejected'
assert_contains 'unavailable router does not hide active config' "$status_output" 'Claude Code  on'

printf '%s\n' '{"env":{"ANTHROPIC_BASE_URL":"https://router.example.test"}}' >"$config_root/.claude/settings.json"
status_output="$(WEAVE_ROUTER_KEY=rk_synthetic_status_1234 run_status "$config_root" user)"
assert_contains 'CLI-only key does not imply Claude is authenticated' "$status_output" 'router key header is missing'
assert_not_contains 'missing live key is not on' "$status_output" 'Claude Code  on'

config_root="$work/project"
mv "$config_root/.claude/.weave-parked.json" "$config_root/saved-router.json"
printf '%s\n' '{"env":{"ANTHROPIC_BASE_URL":"https://api.anthropic.com","ANTHROPIC_CUSTOM_HEADERS":"X-Weave-Router-Key: rk_synthetic_status_1234"}}' >"$config_root/.claude/settings.local.json"
status_output="$(run_status "$config_root" project)"
assert_contains 'local direct override without parked file reports off' "$status_output" 'Claude Code  off'
assert_not_contains 'committed URL cannot override local direct setting' "$status_output" 'Claude Code  on'
status_output="$(run_status "$config_root" project --dir "$config_root")"
assert_contains 'explicit project directory respects local direct override' "$status_output" 'Claude Code  off'

printf '%s\n' '{"env":{"ANTHROPIC_CUSTOM_HEADERS":"X-Weave-Router-Key: rk_synthetic_status_1234"}}' >"$config_root/.claude/settings.local.json"
status_output="$(run_status "$config_root" project)"
assert_contains 'split project URL and local key reports on' "$status_output" 'Claude Code  on'
status_output="$(run_status "$config_root" project --dir "$config_root")"
assert_contains 'explicit project directory combines committed URL and local key' "$status_output" 'Claude Code  on'

printf '%s\n' '{}' >"$config_root/.claude/settings.json"
cp "$config_root/saved-router.json" "$config_root/.claude/settings.local.json"
status_output="$(run_status "$config_root" project)"
assert_contains 'local-only project config reports on' "$status_output" 'Claude Code  on'
status_output="$(run_status "$config_root" project --dir "$config_root")"
assert_contains 'explicit project directory reads local-only config' "$status_output" 'Claude Code  on'
cp "$config_root/saved-router.json" "$config_root/.claude/.weave-parked.json"
status_output="$(run_status "$config_root" project)"
assert_contains 'stale parked file cannot override active project settings' "$status_output" 'Claude Code  on'
status_output="$(run_status "$config_root" project --dir "$config_root")"
assert_contains 'explicit project directory ignores stale parked credentials' "$status_output" 'Claude Code  on'
mv "$config_root/.claude/.weave-parked.json" "$config_root/saved-router.json"

cp "$config_root/saved-router.json" "$config_root/.claude/settings.json"
printf '%s\n' '{"env":{"ANTHROPIC_CUSTOM_HEADERS":"X-App: claude-code"}}' >"$config_root/.claude/settings.local.json"
status_output="$(run_status "$config_root" project)"
assert_contains 'local headers override a committed router key' "$status_output" 'router key header is missing'
assert_not_contains 'overridden key is not active routing' "$status_output" 'Claude Code  on'
status_output="$(run_status "$config_root" project --dir "$config_root")"
assert_contains 'explicit project directory respects local header override' "$status_output" 'router key header is missing'
assert_not_contains 'explicit project directory does not use overridden key' "$status_output" 'on in saved settings'

assert_not_contains 'status output redacts credentials' "$status_output" 'rk_synthetic_status_1234'

config_root="$work/user"
printf '%s\n' '{"env":{"ANTHROPIC_BASE_URL":"https://proxy.example.test","ANTHROPIC_CUSTOM_HEADERS":"Authorization: Bearer proxy_synthetic_status_1234"}}' >"$config_root/.claude/settings.json"
status_output="$(WEAVE_ROUTER_KEY=rk_synthetic_status_1234 run_status "$config_root" user)"
assert_contains 'proxy without Weave header identifies missing Weave authentication' "$status_output" 'Weave-key authentication is not configured'
assert_contains 'proxy authentication is not assessed by the status check' "$status_output" 'other authentication methods are not checked'
assert_not_contains 'proxy credentials are not declared invalid' "$status_output" "requests won't authenticate"
assert_not_contains 'proxy credentials do not prompt a reinstall' "$status_output" 'Run the installer to add your key'
assert_not_contains 'status output redacts proxy credentials' "$status_output" 'proxy_synthetic_status_1234'
assert_not_contains 'status never performs inference' "$(cat "$REQUEST_LOG")" '/v1/messages'
assert_not_contains 'status never mutates router state' "$(cat "$REQUEST_LOG")" 'POST '

mixed_root="$work/mixed"
mkdir -p "$mixed_root/.claude" "$mixed_root/.codex"
printf '%s\n' '{"env":{"ANTHROPIC_BASE_URL":"https://router.example.test"}}' >"$mixed_root/.claude/settings.json"
cat >"$mixed_root/.codex/config.toml" <<'TOML'
model_provider = "weave"

[model_providers.weave]
base_url = "https://router.example.test"
name = "Weave Router"
wire_api = "responses"

[model_providers.weave.http_headers]
X-Weave-Router-Key = "rk_synthetic_status_1234"
TOML
status_rc=0
status_output="$(bash "$installer" status --dir "$mixed_root" --quiet --non-interactive 2>&1)" || status_rc=$?
assert_contains 'Claude without a key still gets its own row' "$status_output" 'Claude Code  router key missing'
assert_contains 'a keyless Claude does not hide a working Codex' "$status_output" 'Codex        on'
assert_contains 'status checks the Codex key when Claude has none' "$status_output" 'accepted'
assert_contains 'keyless Claude status exits 0' "$status_rc" '0'

empty_root="$work/empty"
mkdir -p "$empty_root"
status_rc=0
status_output="$(bash "$installer" status --dir "$empty_root" --quiet --non-interactive 2>&1)" || status_rc=$?
assert_contains 'empty install reports no router' "$status_output" 'Router   not set up'
assert_contains 'empty install lists Claude with its install command' "$status_output" 'Claude Code  not set up'
assert_contains 'empty install lists Codex with its install command' "$status_output" 'Codex        not set up'
assert_contains 'empty install status exits 0' "$status_rc" '0'

pi_root="$work/pi"
request_log_before="$(cat "$REQUEST_LOG")"
mkdir -p "$pi_root/.pi"
printf '%s\n' '{"providers":{"weave":{"baseUrl":"https://router.example.test"}}}' >"$pi_root/.pi/models.json"
printf '%s\n' 'rk_synthetic_status_1234' >"$pi_root/.pi/.weave_router_key"
printf '%s\n' '{"defaultProvider":"weave","defaultModel":"auto"}' >"$pi_root/.pi/settings.json"
status_output="$(bash "$installer" status --pi --dir "$pi_root" --quiet 2>&1)" || {
  printf 'FAIL: Pi status failed: %s\n' "$status_output" >&2
  exit 1
}
assert_contains 'Pi status reports its saved Weave default' "$status_output" 'Pi           on (default model weave/auto)'

pi_home="$work/pi-home"
mkdir -p "$pi_home/.pi"
pi_agent="$pi_home/agent-config"
mkdir -p "$pi_agent"
ln -s "$pi_agent" "$pi_home/.pi/agent"
ln -s "$pi_root/.pi/models.json" "$pi_agent/models.json"
ln -s "$pi_root/.pi/settings.json" "$pi_agent/settings.json"
status_output="$(HOME="$pi_home" bash "$installer" status --pi --quiet 2>&1)"
assert_contains 'Pi status follows user-scope config links' "$status_output" 'Pi           on (default model weave/auto)'
pi_linked="$work/pi-linked"
mkdir -p "$pi_linked"
ln -s "$pi_agent" "$pi_linked/.pi"
status_output="$(bash "$installer" status --pi --dir "$pi_linked" --quiet 2>&1)"
assert_contains 'Pi status does not follow config links in an explicit directory' "$status_output" 'Pi           unknown (cannot read Weave provider configuration)'
pi_missing_home="$work/pi-missing-home"
pi_missing_agent="$pi_missing_home/missing-agent"
mkdir -p "$pi_missing_home/.pi"
ln -s "$pi_missing_agent" "$pi_missing_home/.pi/agent"
status_output="$(HOME="$pi_missing_home" bash "$installer" status --pi --quiet 2>&1)"
assert_contains 'Pi status does not recommend installing over a broken user agent link' "$status_output" 'Pi           unknown (cannot read Weave provider configuration)'
if [ -e "$pi_missing_agent" ] || [ ! -L "$pi_missing_home/.pi/agent" ]; then
  printf 'FAIL: Pi status modified a broken agent link or created its target\n' >&2
  failures=$((failures + 1))
fi

git -C "$pi_root" init -q
git -C "$pi_root" add -f .pi/models.json
mv "$pi_root/.pi/.weave_router_key" "$pi_root/unused-key"
ln -s "$pi_root/missing-key" "$pi_root/.pi/.weave_router_key"
status_output="$(cd "$pi_root" && bash "$installer" status --pi --scope project --quiet 2>&1)"
assert_contains 'Pi status reports the project default with a dangling key link' "$status_output" 'Pi           on (default model weave/auto)'

printf '%s\n' '{"defaultProvider":"weave","defaultModel":"claude-sonnet-4-6"}' >"$pi_root/.pi/settings.json"
status_output="$(bash "$installer" status --pi --dir "$pi_root" --quiet 2>&1)"
assert_contains 'Pi status recognizes a legacy Weave default' "$status_output" 'Pi           on (saved provider weave; legacy default)'

printf '%s\n' '{"defaultProvider":"anthropic","defaultModel":"direct-model"}' >"$pi_root/.pi/settings.json"
status_output="$(bash "$installer" status --pi --dir "$pi_root" --quiet 2>&1)"
assert_contains 'Pi status distinguishes a direct default' "$status_output" 'Pi           off (Weave is not the default model)'

printf '%s\n' '{' >"$pi_root/.pi/settings.json"
status_output="$(bash "$installer" status --pi --dir "$pi_root" --quiet 2>&1)"
assert_contains 'Pi status distinguishes unreadable settings' "$status_output" 'Pi           installed (saved default unknown)'

printf '%s\n' '{"defaultProvider":"weave","defaultModel":"auto"}' '{"defaultProvider":"anthropic","defaultModel":"direct-model"}' >"$pi_root/.pi/settings.json"
status_output="$(bash "$installer" status --pi --dir "$pi_root" --quiet 2>&1)"
assert_contains 'Pi status does not interpret concatenated settings objects as defaults' "$status_output" 'Pi           installed (saved default unknown)'

pi_settings_only="$work/pi-settings-only"
mkdir -p "$pi_settings_only/.pi"
printf '%s\n' '{"defaultProvider":"weave","defaultModel":"auto"}' >"$pi_settings_only/.pi/settings.json"
status_output="$(bash "$installer" status --pi --dir "$pi_settings_only" --quiet 2>&1)"
assert_contains 'Pi status surfaces a Weave default without installer provider configuration' "$status_output" 'saved default selects Weave (no installer provider configuration)'

pi_bad_dir="$work/pi-bad-dir"
mkdir -p "$pi_bad_dir"
: >"$pi_bad_dir/.pi"
status_output="$(bash "$installer" status --pi --dir "$pi_bad_dir" --quiet 2>&1)"
assert_contains 'Pi status does not recommend installing over a file' "$status_output" 'Pi           unknown (cannot read Weave provider configuration)'

printf '%s\n' '{' >"$pi_root/.pi/models.json"
status_output="$(bash "$installer" status --pi --dir "$pi_root" --quiet 2>&1)"
assert_contains 'Pi status distinguishes unreadable provider config from an absent install' "$status_output" 'Pi           unknown (cannot read Weave provider configuration)'

printf '%s\n' '{"providers":{"weave":null}}' >"$pi_root/.pi/models.json"
status_output="$(bash "$installer" status --pi --dir "$pi_root" --quiet 2>&1)"
assert_contains 'Pi status reports a null Weave provider as malformed' "$status_output" 'Pi           unknown (cannot read Weave provider configuration)'

status_output="$(bash "$installer" status --pi --dir "$empty_root" --quiet 2>&1)"
assert_contains 'Pi status reports an absent install' "$status_output" 'Pi           not set up'
assert_contains 'Pi status suggests installing in the selected directory' "$status_output" "--pi --dir $empty_root"
if [ -e "$empty_root/.pi" ]; then
  printf 'FAIL: Pi status created a config directory\n' >&2
  failures=$((failures + 1))
fi
if [ "$request_log_before" != "$(cat "$REQUEST_LOG")" ]; then
  printf 'FAIL: Pi status contacted a router\n' >&2
  failures=$((failures + 1))
fi

printf '\nFailures: %s\n' "$failures"
[ "$failures" -eq 0 ]
