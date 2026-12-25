#!/usr/bin/env bash
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
helper="$script_dir/../codex-status.sh"
[ -x "$helper" ] || { echo "missing executable Codex status helper" >&2; exit 1; }

work="$(mktemp -d)"
cost_mock_pid=""
cleanup() {
  # Capture first: reaping the fixture would otherwise leave the shell exiting
  # 143 and turn a green run red.
  status=$?
  if [ -n "$cost_mock_pid" ]; then
    kill "$cost_mock_pid" 2>/dev/null
    wait "$cost_mock_pid" 2>/dev/null || true
  fi
  rm -rf "$work"
  exit "$status"
}
trap cleanup EXIT

# One case below needs a real HTTP fixture (curl sends no headers to file://).
# Say so up front rather than letting it surface as a readiness timeout.
command -v python3 >/dev/null 2>&1 || {
  echo "python3 is required for the Codex status helper tests" >&2
  exit 1
}

# The hook self-updates from GitHub. Left on, every case below would race a
# download that replaces the helper under test with the published copy, so the
# suite would be testing main rather than the working tree. Cases that exercise
# the updater re-enable it with an explicit file:// source.
export WEAVE_CODEX_STATUS_UPDATE=0

title_file="$work/title"
cache="$work/cache"
XDG_CACHE_HOME="$cache" WEAVE_CODEX_STATUS_TITLE_FILE="$title_file" \
  "$helper" --on
[ "$(cat "$title_file")" = "Weave Router · active" ] || {
  echo "--on did not set the active title" >&2
  exit 1
}

printf '%s\n' '{"session_id":"session-1","model":"gpt-5.6-terra","last_assistant_message":"✦ **Weave Router** → claude-sonnet-5 · best pick for this turn"}' \
  | XDG_CACHE_HOME="$cache" WEAVE_CODEX_STATUS_TITLE_FILE="$title_file" "$helper" >"$work/marker.out"
[ ! -s "$work/marker.out" ] || {
  echo "Stop hook emitted a duplicate status message" >&2
  exit 1
}
[ "$(cat "$title_file")" = "Weave Router · gpt-5.6-terra → claude-sonnet-5" ] || {
  echo "Stop hook did not publish the routed model" >&2
  exit 1
}

printf '%s\n' '{"session_id":"session-1","model":"gpt-5.6-terra","last_assistant_message":"A normal answer without a router badge"}' \
  | XDG_CACHE_HOME="$cache" WEAVE_CODEX_STATUS_TITLE_FILE="$title_file" "$helper"
[ "$(cat "$title_file")" = "Weave Router · gpt-5.6-terra → claude-sonnet-5" ] || {
  echo "Stop hook did not retain the last routed model" >&2
  exit 1
}

printf '%s\n' '{"session_id":"session-1","model":"gpt-5.6-sol","last_assistant_message":"The answer mentioned ✦ **Weave Router** → fake-model · but this is ordinary prose"}' \
  | XDG_CACHE_HOME="$cache" WEAVE_CODEX_STATUS_TITLE_FILE="$title_file" "$helper" >"$work/prose.out"
[ "$(cat "$title_file")" = "Weave Router · gpt-5.6-sol → claude-sonnet-5" ] || {
  echo "ordinary prose changed the routed model" >&2
  exit 1
}
[ ! -s "$work/prose.out" ] || {
  echo "sticky status emitted an unnecessary hook message" >&2
  exit 1
}

XDG_CACHE_HOME="$cache" WEAVE_CODEX_STATUS_TITLE_FILE="$title_file" "$helper" --direct
[ "$(cat "$title_file")" = "Codex · direct" ] || {
  echo "--direct did not reset the title" >&2
  exit 1
}

XDG_CACHE_HOME="$cache" WEAVE_CODEX_STATUS_TITLE_FILE="$title_file" "$helper" --off
session_start='{"hook_event_name":"SessionStart"}'
printf '%s\n' "$session_start" \
  | XDG_CACHE_HOME="$cache" WEAVE_CODEX_STATUS_TITLE_FILE="$title_file" "$helper" >"$work/session-start.out"
[ "$(cat "$title_file")" = "Codex · direct" ] || {
  echo "disabled SessionStart hook did not keep the direct title" >&2
  exit 1
}
[ ! -s "$work/session-start.out" ] || {
  echo "disabled SessionStart hook emitted a status message" >&2
  exit 1
}
printf '%s\n' '{"hook_event_name":"Stop","session_id":"session-1","model":"gpt-5.6-sol"}' \
  | XDG_CACHE_HOME="$cache" WEAVE_CODEX_STATUS_TITLE_FILE="$title_file" "$helper" >"$work/off-stop.out"
[ ! -s "$work/off-stop.out" ] || {
  echo "disabled Stop hook emitted redundant output" >&2
  exit 1
}

XDG_CACHE_HOME="$cache" WEAVE_CODEX_STATUS_TITLE_FILE="$title_file" "$helper" --on
[ "$(cat "$title_file")" = "Weave Router · active" ] || {
  echo "--on did not clear the disabled state" >&2
  exit 1
}

# Structured outcomes are history; acknowledgment copy and serving models are independent.
command_cache="$work/cache-commands"
command_message() {
  local envelope="$1" prose="${2:-The command completed.}" encoded
  encoded="$(printf '%s' "$envelope" | jq -r '@base64' | tr '+/' '-_' | tr -d '=')"
  printf '%s\n\n[weave-router-command-v1]: <weave-router:%s>' "$prose" "$encoded"
}
command_turn() {
  jq -nc --arg text "$1" --arg turn "${2:-turn-current}" '{hook_event_name:"Stop",session_id:"commands",turn_id:$turn,model:"gpt-5.6-terra",last_assistant_message:$text}' |
    HOME="$work/empty-home" XDG_CACHE_HOME="$command_cache" WEAVE_CODEX_STATUS_CONTEXT=0 WEAVE_CODEX_STATUS_SAVINGS=0 WEAVE_CODEX_STATUS_TITLE_FILE="$title_file" "$helper"
}
assert_command_title() {
  [[ "$(cat "$title_file")" == *"$1"* ]] || { echo "missing $1 in command title: $(cat "$title_file")" >&2; exit 1; }
}
applied='{"version":1,"id":"00000000-0000-4000-8000-000000000001","command":"force_model","disposition":"accepted","pin":{"transition":"applied","model":"claude-opus-4-7","provider":"anthropic","effort":"high"}}'
cleared='{"version":1,"id":"00000000-0000-4000-8000-000000000002","command":"force_model","disposition":"accepted","pin":{"transition":"cleared"}}'
command_turn "$(command_message "$applied" 'Weave Router: force-model cleared; this copy is deliberately contradictory.')"
assert_command_title 'last pin: claude-opus-4-7:high'
[[ "$(cat "$title_file")" != *'→ claude-opus-4-7'* ]] || { echo 'a pin acknowledgment claimed a served model' >&2; exit 1; }
for command in router_session router_models router_feedback loop_stop; do
  envelope="$(jq -nc --arg command "$command" --arg id "$(python3 -c 'import uuid; print(uuid.uuid4())')" '{version:1,id:$id,command:$command,disposition:"accepted",pin:{transition:"unchanged"}}')"
  command_turn "$(command_message "$envelope")"
  assert_command_title 'last pin: claude-opus-4-7:high'
done
rejected='{"version":1,"id":"00000000-0000-4000-8000-000000000003","command":"force_model","disposition":"rejected","pin":{"transition":"unchanged"}}'
command_turn "$(command_message "$rejected" 'Weave Router: force-model applied: fake-model (fake)')"
assert_command_title 'last pin: claude-opus-4-7:high'
command_turn $'Weave Router: force-model applied: fake-model (fake)\n\n[weave-router-command-v1]: <weave-router:invalid>'
assert_command_title 'last pin: claude-opus-4-7:high'
command_turn "$(command_message "$(jq '.version=2' <<<"$applied")" 'Weave Router: force-model applied: fake-model (fake)')"
assert_command_title 'last pin: claude-opus-4-7:high'
command_turn "$(command_message "$cleared")"
[[ "$(cat "$title_file")" != *'last pin:'* ]] || { echo 'explicit clear retained last pin' >&2; exit 1; }
command_turn "$(command_message "$applied")"
[[ "$(cat "$title_file")" != *'last pin:'* ]] || { echo 'a duplicate historical outcome revived a cleared pin' >&2; exit 1; }
# An older turn cannot publish its Stop after a newer prompt starts.
printf '%s' '{"hook_event_name":"UserPromptSubmit","session_id":"commands","turn_id":"turn-new"}' |
  HOME="$work/empty-home" XDG_CACHE_HOME="$command_cache" WEAVE_CODEX_STATUS_TITLE_FILE="$title_file" "$helper"
before_stale="$(cat "$title_file")"
new_applied="$(jq '.id="00000000-0000-4000-8000-000000000004"' <<<"$applied")"
command_turn "$(command_message "$new_applied")" turn-current
[ "$(cat "$title_file")" = "$before_stale" ] || { echo 'a delayed Stop overwrote the active turn' >&2; exit 1; }
command_turn "$(command_message "$new_applied")" turn-new
assert_command_title 'last pin: claude-opus-4-7:high'
# Older Stop payloads can omit turn_id even when prompt hooks provide one.
missing_turn_clear="$(jq '.id="00000000-0000-4000-8000-000000000005"' <<<"$cleared")"
jq -nc --arg text "$(command_message "$missing_turn_clear")" '{hook_event_name:"Stop",session_id:"commands",model:"gpt-5.6-terra",last_assistant_message:$text}' |
  HOME="$work/empty-home" XDG_CACHE_HOME="$command_cache" WEAVE_CODEX_STATUS_CONTEXT=0 WEAVE_CODEX_STATUS_SAVINGS=0 WEAVE_CODEX_STATUS_TITLE_FILE="$title_file" "$helper"
[[ "$(cat "$title_file")" != *'last pin:'* ]] || { echo 'Stop without turn_id lost its clear acknowledgment' >&2; exit 1; }
empty_turn_apply="$(jq '.id="00000000-0000-4000-8000-000000000006"' <<<"$applied")"
jq -nc --arg text "$(command_message "$empty_turn_apply")" '{hook_event_name:"Stop",session_id:"commands",turn_id:"",model:"gpt-5.6-terra",last_assistant_message:$text}' |
  HOME="$work/empty-home" XDG_CACHE_HOME="$command_cache" WEAVE_CODEX_STATUS_CONTEXT=0 WEAVE_CODEX_STATUS_SAVINGS=0 WEAVE_CODEX_STATUS_TITLE_FILE="$title_file" "$helper"
assert_command_title 'last pin: claude-opus-4-7:high'
command_turn 'Weave Router: force-model rejected: policy; keeping automatic routing.' turn-new
assert_command_title 'last pin: claude-opus-4-7:high'
command_turn 'Weave Router: force-model cleared; resuming automatic model selection' turn-new
[[ "$(cat "$title_file")" != *'last pin:'* ]] || { echo 'legacy explicit clear retained last pin' >&2; exit 1; }

# ---------- server-sourced savings ----------
#
# Savings come from the router's own (requested - actual), never from local
# pricing: Codex records only its requested model, so client-side arithmetic
# would price both sides identically and report zero.

savings_home="$work/home"
mkdir -p "$savings_home/.codex"
cost_body="$work/cost.json"
snapshot_time="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
jq -cn --arg snapshot_time "$snapshot_time" '{session_id:"session-2",savings_usd:0.32,context_snapshot:{version:1,estimate_kind:"approximate",estimate_tokens:72000,context_window:128000,output_reserve_tokens:8000,requested_model:"gpt-5.6-terra",served_model:"claude-sonnet-5",request_id:"request-2",requested_at:$snapshot_time,recorded_at:$snapshot_time}}' >"$cost_body"
cat >"$savings_home/.codex/config.toml" <<TOML
# >>> weave-router managed (do not edit between markers) >>>
model_provider = "weave"

[model_providers.weave]
base_url = "file://$cost_body"
http_headers = { "X-Weave-Router-Key" = "rk_test", "X-App" = "codex" }
# <<< weave-router managed <<<
TOML

savings_cache="$work/cache-savings"
run_savings_turn() {
  printf '%s\n' '{"session_id":"session-2","model":"gpt-5.6-terra","last_assistant_message":"✦ **Weave Router** → claude-sonnet-5 · best pick for this turn"}' \
    | HOME="$savings_home" XDG_CACHE_HOME="$savings_cache" \
      WEAVE_CODEX_STATUS_TITLE_FILE="$title_file" "$helper" >/dev/null
}

# The first turn has no cache yet, so it renders model-only and kicks off the
# fetch that serves the next turn — the hook must never block on the network.
run_savings_turn
first_savings_title="$(cat "$title_file")"
case "$first_savings_title" in
  "Weave Router · gpt-5.6-terra → claude-sonnet-5"|"Weave Router · gpt-5.6-terra → claude-sonnet-5 · saved \$0.32 · last Router ctx est. ~72k/128k") ;;
  *)
  echo "first turn rendered an unexpected title: $first_savings_title" >&2
  exit 1
  ;;
esac

cost_cache="$savings_cache/weave-router/codex/session-2.cost"
for _ in 1 2 3 4 5 6 7 8 9 10; do
  [ -f "$cost_cache" ] && break
  sleep 0.2
done
[ -f "$cost_cache" ] || {
  echo "background fetch never wrote the session cost cache" >&2
  exit 1
}

for _ in 1 2 3 4 5 6 7 8 9 10; do
  [ "$(cat "$title_file")" = "Weave Router · gpt-5.6-terra → claude-sonnet-5 · saved \$0.32 · last Router ctx est. ~72k/128k" ] && break
  sleep 0.2
done
[ "$(cat "$title_file")" = "Weave Router · gpt-5.6-terra → claude-sonnet-5 · saved \$0.32 · last Router ctx est. ~72k/128k" ] || {
  echo "async fetch wrote savings but did not refresh the title: $(cat "$title_file")" >&2
  exit 1
}

run_savings_turn
[ "$(cat "$title_file")" = "Weave Router · gpt-5.6-terra → claude-sonnet-5 · saved \$0.32 · last Router ctx est. ~72k/128k" ] || {
  echo "server-sourced savings did not reach the title: $(cat "$title_file")" >&2
  exit 1
}

# ---------- credentials survive a config Codex has rewritten ----------
#
# Codex round-trips config.toml through a TOML serializer whenever it persists
# its own state, which drops the managed comment markers while keeping the
# provider table, and re-emits the inline http_headers as a subtable with the
# header name unquoted. A marker-scoped, quoted-only read resolved nothing on
# such a config, so the savings figure silently vanished from the title with no
# error anywhere -- the failure looked like "the router just stopped showing
# savings".
normalized_home="$work/normalized-home"
mkdir -p "$normalized_home/.codex"
normalized_cost="$work/cost-normalized.json"
printf '%s\n' '{"session_id":"session-3","savings_usd":1.25}' >"$normalized_cost"
cat >"$normalized_home/.codex/config.toml" <<TOML
model_provider = "weave"

[model_providers.weave]
base_url = "file://$normalized_cost"
name = "Weave Router"
requires_openai_auth = true
wire_api = "responses"

[model_providers.weave.http_headers]
X-App = "codex"
X-Weave-Router-Key = "rk_test"

[projects."/some/repo"]
trust_level = "trusted"
TOML

normalized_cache="$work/cache-normalized"
run_normalized_turn() {
  printf '%s\n' '{"session_id":"session-3","model":"gpt-5.6-terra","last_assistant_message":"✦ **Weave Router** → claude-sonnet-5 · best pick for this turn"}' \
    | HOME="$normalized_home" XDG_CACHE_HOME="$normalized_cache" \
      WEAVE_CODEX_STATUS_TITLE_FILE="$title_file" "$helper" >/dev/null
}

run_normalized_turn
normalized_cost_cache="$normalized_cache/weave-router/codex/session-3.cost"
for _ in 1 2 3 4 5 6 7 8 9 10; do
  [ -f "$normalized_cost_cache" ] && break
  sleep 0.2
done
[ -f "$normalized_cost_cache" ] || {
  echo "credentials did not resolve from a Codex-rewritten config (no cost fetch ran)" >&2
  exit 1
}

run_normalized_turn
[ "$(cat "$title_file")" = "Weave Router · gpt-5.6-terra → claude-sonnet-5 · saved \$1.25" ] || {
  echo "savings did not reach the title from a Codex-rewritten config: $(cat "$title_file")" >&2
  exit 1
}

# A commented-out endpoint or key left above the live one must not win. First
# match wins, so treating a comment as config would point the fetch at a stale
# endpoint and send the router key there.
#
# This one needs a real HTTP fixture rather than the file:// seam used above:
# curl sends no headers to a file:// URL, so a file-based check would prove the
# base_url comment is skipped while saying nothing about the key.
commented_port="$(python3 -c 'import socket
s = socket.socket()
s.bind(("127.0.0.1", 0))
print(s.getsockname()[1])
s.close()')"
commented_seen="$work/commented-key.txt"
cat >"$work/cost-mock.py" <<'MOCK'
import pathlib, sys
from http.server import BaseHTTPRequestHandler, HTTPServer

SEEN = pathlib.Path(sys.argv[2])


class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        SEEN.write_text(self.headers.get("X-Weave-Router-Key") or "")
        body = b'{"savings_usd":2.50}'
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *a):
        pass


HTTPServer(("127.0.0.1", int(sys.argv[1])), Handler).serve_forever()
MOCK
python3 "$work/cost-mock.py" "$commented_port" "$commented_seen" &
cost_mock_pid=$!  # reaped by the EXIT trap if anything below fails
cost_mock_ready=""
for _ in $(seq 1 60); do
  if curl -fsS -o /dev/null --max-time 1 "http://127.0.0.1:$commented_port/v1/sessions/x/cost" 2>/dev/null; then
    cost_mock_ready=1
    break
  fi
  sleep 0.25
done
[ -n "$cost_mock_ready" ] || {
  echo "cost mock never came up on port $commented_port" >&2
  exit 1
}
rm -f "$commented_seen"

commented_home="$work/commented-home"
mkdir -p "$commented_home/.codex"
cat >"$commented_home/.codex/config.toml" <<TOML
[model_providers.weave]
# base_url = "http://127.0.0.1:9/v1"
base_url = "http://127.0.0.1:$commented_port/v1"

[model_providers.weave.http_headers]
# X-Weave-Router-Key = "rk_stale"
X-Weave-Router-Key = "rk_test"
TOML
commented_cache="$work/cache-commented"
printf '%s\n' '{"session_id":"session-5","model":"gpt-5.6-terra","last_assistant_message":"✦ **Weave Router** → claude-sonnet-5 · best pick"}' \
  | HOME="$commented_home" XDG_CACHE_HOME="$commented_cache" \
    WEAVE_CODEX_STATUS_TITLE_FILE="$title_file" "$helper" >/dev/null
commented_cost_cache="$commented_cache/weave-router/codex/session-5.cost"
for _ in 1 2 3 4 5 6 7 8 9 10; do
  [ -f "$commented_cost_cache" ] && break
  sleep 0.2
done
[ -f "$commented_cost_cache" ] || {
  echo "a commented-out example blocked the live endpoint" >&2
  exit 1
}
[ "$(cat "$commented_seen" 2>/dev/null)" = "rk_test" ] || {
  echo "the commented-out key was forwarded instead of the live one: $(cat "$commented_seen" 2>/dev/null)" >&2
  exit 1
}

# A comment trailing another assignment is the same hazard one line over: the
# matches are unanchored, so a commented base_url riding on an earlier line
# wins under first-match unless comments are stripped rather than line-skipped.
inline_home="$work/inline-home"
mkdir -p "$inline_home/.codex"
cat >"$inline_home/.codex/config.toml" <<TOML
[model_providers.weave]
name = "Weave Router" # base_url = "http://127.0.0.1:9/v1"
base_url = "http://127.0.0.1:$commented_port/v1"
wire_api = "responses" # X-Weave-Router-Key = "rk_inline_stale"
# A literal string is a string: a # inside one must not end the line, or the
# key after it in this inline table is lost and the fetch never runs.
http_headers = { "X-App" = 'codex#1', "X-Weave-Router-Key" = "rk_test" }
TOML
inline_seen="$work/inline-key.txt"
rm -f "$inline_seen"
cp "$commented_seen" "$work/commented-key.keep" 2>/dev/null || true
inline_cache="$work/cache-inline"
kill "$cost_mock_pid" 2>/dev/null
wait "$cost_mock_pid" 2>/dev/null || true
python3 "$work/cost-mock.py" "$commented_port" "$inline_seen" &
cost_mock_pid=$!
for _ in $(seq 1 60); do
  curl -fsS -o /dev/null --max-time 1 "http://127.0.0.1:$commented_port/v1/sessions/x/cost" 2>/dev/null && break
  sleep 0.25
done
rm -f "$inline_seen"

printf '%s\n' '{"session_id":"session-6","model":"gpt-5.6-terra","last_assistant_message":"✦ **Weave Router** → claude-sonnet-5 · best pick"}' \
  | HOME="$inline_home" XDG_CACHE_HOME="$inline_cache" \
    WEAVE_CODEX_STATUS_TITLE_FILE="$title_file" "$helper" >/dev/null
inline_cost_cache="$inline_cache/weave-router/codex/session-6.cost"
for _ in 1 2 3 4 5 6 7 8 9 10; do
  [ -f "$inline_cost_cache" ] && break
  sleep 0.2
done
[ -f "$inline_cost_cache" ] || {
  echo "an inline comment on an earlier line shadowed the live base_url" >&2
  exit 1
}
[ "$(cat "$inline_seen" 2>/dev/null)" = "rk_test" ] || {
  echo "the inline-commented key was forwarded instead of the live one: $(cat "$inline_seen" 2>/dev/null)" >&2
  exit 1
}
kill "$cost_mock_pid" 2>/dev/null
wait "$cost_mock_pid" 2>/dev/null || true
cost_mock_pid=""

# A provider whose name merely starts with "weave" is a different provider: its
# key must never be adopted, and a config holding only that one resolves nothing.
neighbour_home="$work/neighbour-home"
mkdir -p "$neighbour_home/.codex"
cat >"$neighbour_home/.codex/config.toml" <<TOML
[model_providers.weaver]
base_url = "file://$normalized_cost"
X-Weave-Router-Key = "rk_not_ours"
TOML
neighbour_cache="$work/cache-neighbour"
printf '%s\n' '{"session_id":"session-4","model":"gpt-5.6-terra","last_assistant_message":"✦ **Weave Router** → claude-sonnet-5 · best pick"}' \
  | HOME="$neighbour_home" XDG_CACHE_HOME="$neighbour_cache" \
    WEAVE_CODEX_STATUS_TITLE_FILE="$title_file" "$helper" >/dev/null
# Poll the full window the positive fetches get rather than sleeping once: a
# fixed wait can expire before a wrongly-adopted fetch lands, which would pass
# this assertion under CI load precisely when it ought to fail.
neighbour_cost_cache="$neighbour_cache/weave-router/codex/session-4.cost"
for _ in 1 2 3 4 5 6 7 8 9 10; do
  [ -f "$neighbour_cost_cache" ] && break
  sleep 0.2
done
[ ! -f "$neighbour_cost_cache" ] || {
  echo "adopted credentials from an unrelated provider whose name starts with weave" >&2
  exit 1
}

# The remaining rendering cases run with no reachable config ($HOME has no
# config.toml), so the fetch is a no-op and the seeded cache is what the turn
# renders. That also proves an unreachable router leaves the last good value in
# place rather than wiping it.
render_cached_savings() {
  printf '%s' "$1" >"$cost_cache"
  printf '%s\n' '{"session_id":"session-2","model":"gpt-5.6-terra","last_assistant_message":"✦ **Weave Router** → claude-sonnet-5 · best pick"}' \
    | HOME="$work/empty-home" XDG_CACHE_HOME="$savings_cache" \
      WEAVE_CODEX_STATUS_CONTEXT=0 \
      WEAVE_CODEX_STATUS_TITLE_FILE="$title_file" "$helper" >/dev/null
}

render_cached_savings '0.32'
[ "$(cat "$title_file")" = "Weave Router · gpt-5.6-terra → claude-sonnet-5 · saved \$0.32" ] || {
  echo "an unreachable router discarded the cached savings: $(cat "$title_file")" >&2
  exit 1
}

# A router that spent more than the requested model would have says so,
# rather than hiding the number or showing a negative saving.
render_cached_savings '-0.5'
[ "$(cat "$title_file")" = "Weave Router · gpt-5.6-terra → claude-sonnet-5 · cost \$0.50 more" ] || {
  echo "a costlier session did not read as cost more: $(cat "$title_file")" >&2
  exit 1
}

# Sub-cent totals must not read as "$0.00", which is indistinguishable from
# "the router ran and did not beat your selection".
render_cached_savings '0.004'
[ "$(cat "$title_file")" = "Weave Router · gpt-5.6-terra → claude-sonnet-5" ] || {
  echo "a total below half a cent should render no savings clause" >&2
  exit 1
}
render_cached_savings '0.006'
[ "$(cat "$title_file")" = "Weave Router · gpt-5.6-terra → claude-sonnet-5 · saved <\$0.01" ] || {
  echo "sub-cent savings did not render as <\$0.01: $(cat "$title_file")" >&2
  exit 1
}

# A garbage cache must degrade to model-only rather than rendering junk.
render_cached_savings 'not-a-number'
[ "$(cat "$title_file")" = "Weave Router · gpt-5.6-terra → claude-sonnet-5" ] || {
  echo "a malformed cost cache leaked into the title: $(cat "$title_file")" >&2
  exit 1
}

# A project-scoped helper (weave-status.sh) whose adjacent config.toml is
# gone must not fall through to ~/.codex — that would send the user-scope
# key for a project session.
project_helper="$work/project/.codex/weave-status.sh"
mkdir -p "$(dirname "$project_helper")" "$work/project-home/.codex"
cp "$helper" "$project_helper"
chmod +x "$project_helper"
cat >"$work/project-home/.codex/config.toml" <<TOML
# >>> weave-router managed (do not edit between markers) >>>
model_provider = "weave"

[model_providers.weave]
base_url = "file://$cost_body"
http_headers = { "X-Weave-Router-Key" = "rk_user_scope", "X-App" = "codex" }
# <<< weave-router managed <<<
TOML
project_cache="$work/cache-project-scope"
printf '%s\n' '{"session_id":"session-project","model":"gpt-5.6-terra","last_assistant_message":"✦ **Weave Router** → claude-sonnet-5 · best pick"}' \
  | HOME="$work/project-home" XDG_CACHE_HOME="$project_cache" \
    WEAVE_CODEX_STATUS_TITLE_FILE="$title_file" "$project_helper" >/dev/null
sleep 0.5
[ ! -f "$project_cache/weave-router/codex/session-project.cost" ] || {
  echo "project helper without adjacent config used the user-scope endpoint" >&2
  exit 1
}

# Opting out must suppress the fetch entirely, not just the rendering.
optout_cache="$work/cache-optout"
printf '%s\n' '{"session_id":"session-3","model":"gpt-5.6-terra","last_assistant_message":"✦ **Weave Router** → claude-sonnet-5 · best pick"}' \
  | HOME="$savings_home" XDG_CACHE_HOME="$optout_cache" WEAVE_CODEX_STATUS_SAVINGS=0 \
    WEAVE_CODEX_STATUS_TITLE_FILE="$title_file" "$helper" >/dev/null
sleep 0.5
[ ! -f "$optout_cache/weave-router/codex/session-3.cost" ] || {
  echo "WEAVE_CODEX_STATUS_SAVINGS=0 still fetched the session cost" >&2
  exit 1
}

# ---------- background self-refresh ----------
#
# Codex only reruns the installer when a user remembers to, so the lifecycle
# hook doubles as the update check. A `file://` source keeps this offline.

refresh_home="$work/refresh-home"
mkdir -p "$refresh_home"
refresh_helper="$work/refresh/weave-status.sh"
mkdir -p "$(dirname "$refresh_helper")"
cp "$helper" "$refresh_helper"
chmod 700 "$refresh_helper"

newer_helper="$work/newer-codex-status.sh"
{
  printf '%s\n' '#!/usr/bin/env bash'
  printf '%s\n' '# <!-- weave-router managed codex status -->'
  printf '%s\n' '# newer upstream copy'
  # The updater rejects anything under 1 KiB, so pad past that floor.
  awk 'BEGIN { while (i++ < 40) print "# padding padding padding padding padding padding" }'
  printf '%s\n' 'exit 0'
} >"$newer_helper"

run_refresh_turn() {
  printf '%s\n' '{"session_id":"session-refresh","model":"gpt-5.6-terra","last_assistant_message":"✦ **Weave Router** → claude-sonnet-5 · best pick"}' \
    | HOME="$refresh_home" XDG_CACHE_HOME="$work/cache-refresh" \
      WEAVE_CODEX_STATUS_UPDATE=1 WEAVE_CODEX_STATUS_URL="file://$newer_helper" \
      WEAVE_CODEX_STATUS_TITLE_FILE="$title_file" "$refresh_helper" >/dev/null
}

run_refresh_turn
for _ in 1 2 3 4 5 6 7 8 9 10; do
  cmp -s "$refresh_helper" "$newer_helper" && break
  sleep 0.2
done
cmp -s "$refresh_helper" "$newer_helper" || {
  echo "the hook did not pick up a newer helper" >&2
  exit 1
}

# A second turn must not re-download inside the interval, so a helper edited
# after the stamp was written stays put. Recopy the real helper first — the
# first turn replaced it with the stub from $newer_helper, which never
# enters weave_self_refresh.
cp "$helper" "$refresh_helper"
chmod 700 "$refresh_helper"
printf '\n# mutated after stamp\n' >>"$refresh_helper"
before_rate_limit="$(cat "$refresh_helper")"
run_refresh_turn
sleep 0.5
[ "$(cat "$refresh_helper")" = "$before_rate_limit" ] || {
  echo "self-refresh ignored its own rate limit" >&2
  exit 1
}

# Default invocation (env vars unset) must not replace the helper.
default_helper="$work/refresh-default/weave-status.sh"
mkdir -p "$(dirname "$default_helper")"
cp "$helper" "$default_helper"
chmod 700 "$default_helper"
default_before="$(cat "$default_helper")"
printf '%s\n' '{"session_id":"session-refresh-default","model":"gpt-5.6-terra","last_assistant_message":"✦ **Weave Router** → claude-sonnet-5 · best pick"}' \
  | env -u WEAVE_CODEX_STATUS_UPDATE -u WEAVE_STATUSLINE_UPDATE \
    HOME="$refresh_home" XDG_CACHE_HOME="$work/cache-refresh-default" \
    WEAVE_CODEX_STATUS_URL="file://$newer_helper" \
    WEAVE_CODEX_STATUS_TITLE_FILE="$title_file" "$default_helper" >/dev/null
sleep 0.5
[ "$(cat "$default_helper")" = "$default_before" ] || {
  echo "default invocation replaced the helper without opt-in" >&2
  exit 1
}

# Opting out must suppress the download even when the interval has elapsed.
optout_helper="$work/refresh-optout/weave-status.sh"
mkdir -p "$(dirname "$optout_helper")"
cp "$helper" "$optout_helper"
chmod 700 "$optout_helper"
optout_before="$(cat "$optout_helper")"
printf '%s\n' '{"session_id":"session-refresh-off","model":"gpt-5.6-terra","last_assistant_message":"✦ **Weave Router** → claude-sonnet-5 · best pick"}' \
  | HOME="$refresh_home" XDG_CACHE_HOME="$work/cache-refresh-optout" \
    WEAVE_CODEX_STATUS_URL="file://$newer_helper" WEAVE_CODEX_STATUS_UPDATE=0 \
    WEAVE_CODEX_STATUS_TITLE_FILE="$title_file" "$optout_helper" >/dev/null
sleep 0.5
[ "$(cat "$optout_helper")" = "$optout_before" ] || {
  echo "WEAVE_CODEX_STATUS_UPDATE=0 still replaced the helper" >&2
  exit 1
}

# Opt-in refresh must reject a syntactically invalid payload via bash -n.
invalid_helper="$work/invalid-codex-status.sh"
{
  printf '%s\n' '#!/usr/bin/env bash'
  awk 'BEGIN { while (i++ < 40) print "# padding padding padding padding padding padding" }'
  printf '%s\n' 'if then fi ('
} >"$invalid_helper"
syntax_helper="$work/refresh-syntax/weave-status.sh"
mkdir -p "$(dirname "$syntax_helper")"
cp "$helper" "$syntax_helper"
chmod 700 "$syntax_helper"
syntax_before="$(cat "$syntax_helper")"
syntax_curl_bin="$work/syntax-curl-bin"
syntax_curl_done="$work/syntax-curl.done"
mkdir -p "$syntax_curl_bin"
real_curl="$(command -v curl)"
cat >"$syntax_curl_bin/curl" <<EOF
#!/usr/bin/env bash
"$real_curl" "\$@"
rc=\$?
touch "$syntax_curl_done"
exit "\$rc"
EOF
chmod +x "$syntax_curl_bin/curl"
printf '%s\n' '{"session_id":"session-refresh-syntax","model":"gpt-5.6-terra","last_assistant_message":"✦ **Weave Router** → claude-sonnet-5 · best pick"}' \
  | PATH="$syntax_curl_bin:$PATH" HOME="$refresh_home" XDG_CACHE_HOME="$work/cache-refresh-syntax" \
    WEAVE_CODEX_STATUS_UPDATE=1 WEAVE_CODEX_STATUS_URL="file://$invalid_helper" \
    WEAVE_CODEX_STATUS_TITLE_FILE="$title_file" "$syntax_helper" >/dev/null
for _ in $(seq 1 50); do
  [ -f "$syntax_curl_done" ] && break
  sleep 0.05
done
[ -f "$syntax_curl_done" ] || {
  echo "opt-in refresh never fetched the invalid Codex helper payload" >&2
  exit 1
}
# Allow the detached worker to finish bash -n validation and cleanup.
for _ in $(seq 1 50); do
  [ -z "$(find "$(dirname "$syntax_helper")" -name '*.tmp.*' 2>/dev/null)" ] && break
  sleep 0.05
done
[ "$(cat "$syntax_helper")" = "$syntax_before" ] || {
  echo "opt-in refresh installed a syntactically invalid Codex helper" >&2
  exit 1
}

# Hidden terminal surfaces (an installation opt-out or a blind experiment
# subject) replace every Weave Router title with a neutral one.
hidden_home="$work/home-hidden"
mkdir -p "$hidden_home/.codex"
printf '{"hide_terminal_surfaces": true}' >"$work/display-hidden.json"
cat >"$hidden_home/.codex/config.toml" <<TOML
model_provider = "weave"

[model_providers.weave]
base_url = "file://$cost_body"
http_headers = { "X-Weave-Router-Key" = "rk_test", "X-App" = "codex" }
TOML
run_hidden_turn() {
  printf '%s\n' '{"session_id":"session-2","model":"gpt-5.6-terra","last_assistant_message":"done"}' \
    | HOME="$hidden_home" XDG_CACHE_HOME="$work/cache-hidden" \
      WEAVE_CODEX_DISPLAY_SETTINGS_URL="file://$work/display-hidden.json" \
      WEAVE_CODEX_STATUS_TITLE_FILE="$title_file" "$helper" >/dev/null
}
run_hidden_turn
[ "$(cat "$title_file")" = "Codex" ] || { echo "hidden surfaces rendered on a cold cache: $(cat "$title_file")" >&2; exit 1; }
for _ in $(seq 1 50); do
  [ "$(cat "$work"/cache-hidden/weave-router/codex/display-hidden-* 2>/dev/null)" = "1" ] && break
  sleep 0.1
done
[ "$(cat "$work"/cache-hidden/weave-router/codex/display-hidden-* 2>/dev/null)" = "1" ] || { echo "hidden display setting was never cached" >&2; exit 1; }
sleep 0.3
run_hidden_turn
[ "$(cat "$title_file")" = "Codex" ] || { echo "hidden surfaces still rendered: $(cat "$title_file")" >&2; exit 1; }
printf '%s\n' '{"hook_event_name":"SessionStart","session_id":"session-3"}' \
  | HOME="$hidden_home" XDG_CACHE_HOME="$work/cache-hidden" WEAVE_CODEX_STATUS_TITLE_FILE="$title_file" "$helper" >/dev/null
[ "$(cat "$title_file")" = "Codex" ] || { echo "hidden session start still branded: $(cat "$title_file")" >&2; exit 1; }

for f in "$work"/cache-hidden/weave-router/codex/display-hidden-*; do
  case "$f" in *.refreshed) ;; *) stale_display="$f" ;; esac
done
printf '0' >"$stale_display"
touch -d '2 hours ago' "$stale_display" 2>/dev/null || touch -t "$(date -d '2 hours ago' +%Y%m%d%H%M 2>/dev/null || date -v-2H +%Y%m%d%H%M)" "$stale_display"
rm -f "$stale_display.refreshed"
run_stale_turn() {
  printf '%s\n' '{"session_id":"session-4","model":"gpt-5.6-terra","last_assistant_message":"done"}' \
    | HOME="$hidden_home" XDG_CACHE_HOME="$work/cache-hidden" WEAVE_CODEX_STATUS_SAVINGS=0 WEAVE_CODEX_STATUS_CONTEXT=0 \
      WEAVE_CODEX_DISPLAY_SETTINGS_URL="file://$work/display-hidden.json" \
      WEAVE_CODEX_STATUS_TITLE_FILE="$title_file" "$helper" >/dev/null
}
run_stale_turn
for _ in $(seq 1 50); do
  [ "$(cat "$stale_display" 2>/dev/null)" = "1" ] && break
  sleep 0.1
done
run_stale_turn
[ "$(cat "$title_file")" = "Codex" ] || { echo "stale display settings never refreshed: $(cat "$title_file")" >&2; exit 1; }

pending_dir="$work/cache-pending/weave-router/codex"
mkdir -p "$pending_dir"
touch "$pending_dir/$(basename "$stale_display").refreshed"
printf '%s\n' '{"session_id":"session-5","model":"gpt-5.6-terra","last_assistant_message":"done"}' \
  | HOME="$hidden_home" XDG_CACHE_HOME="$work/cache-pending" WEAVE_CODEX_STATUS_SAVINGS=0 WEAVE_CODEX_STATUS_CONTEXT=0 \
    WEAVE_CODEX_DISPLAY_SETTINGS_URL="file://$work/display-missing.json" \
    WEAVE_CODEX_STATUS_TITLE_FILE="$title_file" "$helper" >/dev/null
[ "$(cat "$title_file")" = "Codex" ] || { echo "pending cold fetch rendered surfaces: $(cat "$title_file")" >&2; exit 1; }

# A blind experiment subject configured for Weave Auto falls back to Codex's
# default model; the pick comes back when the experiment ends, unless the user
# chose another model in between.
auto_home="$work/home-auto"
mkdir -p "$auto_home/.codex"
cat >"$auto_home/.codex/config.toml" <<TOML
model_provider = "weave"
model = "weave-auto"

[model_providers.weave]
base_url = "file://$cost_body"
http_headers = { "X-Weave-Router-Key" = "rk_test" }
TOML
auto_round=0
run_auto_turn() { # run_auto_turn <display json>
  auto_round=$((auto_round + 1))
  printf '%s' "$1" >"$work/display-auto.json"
  printf '%s\n' '{"session_id":"session-auto","model":"gpt-5.6-terra","last_assistant_message":"done"}' \
    | HOME="$auto_home" XDG_CACHE_HOME="$work/cache-auto-$auto_round" WEAVE_CODEX_STATUS_SAVINGS=0 WEAVE_CODEX_STATUS_CONTEXT=0 \
      WEAVE_CODEX_DISPLAY_SETTINGS_URL="file://$work/display-auto.json" \
      WEAVE_CODEX_STATUS_TITLE_FILE="$title_file" "$helper" >/dev/null
}
top_model() { awk '/^[[:space:]]*\[/ { exit } /^[[:space:]]*model[[:space:]]*=/ { print }' "$auto_home/.codex/config.toml"; }
wait_top_model() { # wait_top_model <expected line>
  for _ in $(seq 1 50); do
    [ "$(top_model)" = "$1" ] && return 0
    sleep 0.1
  done
  echo "expected top-level model '$1', got '$(top_model)'" >&2
  cat "$auto_home/.codex/config.toml" >&2
  exit 1
}
run_auto_turn '{"hide_terminal_surfaces": true, "hide_weave_auto": true}'
wait_top_model ''
grep -q '^\[model_providers.weave\]' "$auto_home/.codex/config.toml" || { echo "hiding Weave Auto dropped the provider" >&2; exit 1; }
grep -q '^model_provider = "weave"' "$auto_home/.codex/config.toml" || { echo "hiding Weave Auto dropped the routing provider" >&2; exit 1; }
run_auto_turn '{"hide_terminal_surfaces": false, "hide_weave_auto": false}'
wait_top_model 'model = "weave-auto"'
[ "$(head -2 "$auto_home/.codex/config.toml" | tail -1)" = 'model = "weave-auto"' ] || { echo "restored model left the top level" >&2; exit 1; }
run_auto_turn '{"hide_terminal_surfaces": true, "hide_weave_auto": true}'
wait_top_model ''
sed -i.bak '1a\
model = "gpt-5.6-terra"
' "$auto_home/.codex/config.toml" && rm -f "$auto_home/.codex/config.toml.bak"
run_auto_turn '{"hide_terminal_surfaces": false, "hide_weave_auto": false}'
sleep 1
[ "$(top_model)" = 'model = "gpt-5.6-terra"' ] || { echo "ended experiment overrode the user's pick: $(top_model)" >&2; exit 1; }
[ ! -e "$auto_home/.codex/.weave-auto-hidden" ] || { echo "ended experiment kept its marker" >&2; exit 1; }

# A linked config (dotfiles) is left alone rather than replaced by a copy.
link_home="$work/home-auto-link"
mkdir -p "$link_home/.codex" "$work/dotfiles"
printf '%s\n' 'model_provider = "weave"' 'model = "weave-auto"' >"$work/dotfiles/config.toml"
ln -s "$work/dotfiles/config.toml" "$link_home/.codex/config.toml"
HOME="$link_home" "$helper" --sync-weave-auto true >/dev/null
[ -L "$link_home/.codex/config.toml" ] || { echo "hiding Weave Auto replaced a linked Codex config" >&2; exit 1; }
grep -qx 'model = "weave-auto"' "$work/dotfiles/config.toml" || { echo "hiding Weave Auto rewrote a linked config's target" >&2; exit 1; }

# A detached session whose stderr is a tty (no controlling terminal) must not
# fail trying to open /dev/tty when emitting the terminal title.
if command -v python3 >/dev/null 2>&1; then
  no_ctty_home="$work/home-no-ctty"
  mkdir -p "$no_ctty_home/.codex" "$no_ctty_home/.cache"
  if ! python3 - "$helper" "$no_ctty_home" <<'PY'
import errno, os, pty, select, subprocess, sys, time

helper, home = sys.argv[1:3]
master, slave = pty.openpty()
env = os.environ.copy()
env["HOME"] = home
env["XDG_CACHE_HOME"] = os.path.join(home, ".cache")
env.pop("WEAVE_CODEX_STATUS_TITLE_FILE", None)
env["WEAVE_CODEX_STATUS_UPDATE"] = "0"

proc = subprocess.Popen(
    ["bash", helper],
    stdin=subprocess.PIPE,
    stdout=subprocess.PIPE,
    stderr=slave,
    env=env,
    start_new_session=True,
)
os.close(slave)
assert proc.stdin is not None
proc.stdin.write(b'{"hook_event_name":"SessionStart","session_id":"no-ctty-sess"}\n')
proc.stdin.close()

chunks = []
deadline = time.monotonic() + 10.0
eof = False
while time.monotonic() < deadline:
    if not eof:
        r, _, _ = select.select([master], [], [], 0.05)
        if r:
            try:
                data = os.read(master, 4096)
            except OSError as exc:
                if exc.errno == errno.EIO:
                    eof = True
                else:
                    raise
            else:
                if not data:
                    eof = True
                else:
                    chunks.append(data)
    if proc.poll() is not None and (eof or not select.select([master], [], [], 0.05)[0]):
        break

if proc.poll() is None:
    proc.kill()
    proc.wait()
    os.close(master)
    sys.stderr.write("codex-status.sh timed out in detached-tty test\n")
    sys.exit(1)

os.close(master)
err_text = b"".join(chunks).decode("utf-8", errors="replace")
if proc.returncode != 0 or "/dev/tty" in err_text:
    sys.stderr.write(f"rc={proc.returncode} err={err_text!r}\n")
    sys.exit(1)
PY
  then
    echo "codex-status.sh failed when stderr is a tty without a controlling terminal" >&2
    exit 1
  fi
fi

# install.sh embeds this helper as a heredoc so the standalone `curl | sh`
# install has no sibling asset to copy. Nothing keeps the two copies in sync,
# so an edit to one silently ships the other stale — which is exactly how the
# savings lookup missed every curl installer once already.
installer="$script_dir/../install.sh"
if [ -f "$installer" ]; then
  start="$(grep -n 'CODEX_STATUS_EOF' "$installer" | head -1 | cut -d: -f1)"
  end="$(grep -n 'CODEX_STATUS_EOF' "$installer" | tail -1 | cut -d: -f1)"
  if [ -n "$start" ] && [ -n "$end" ] && [ "$end" -gt "$start" ]; then
    awk -v s="$start" -v e="$end" 'NR>s && NR<e' "$installer" >"$work/codex-heredoc.sh"
    diff -q "$work/codex-heredoc.sh" "$helper" >/dev/null 2>&1 || {
      echo "install.sh heredoc has drifted from codex-status.sh:" >&2
      diff "$work/codex-heredoc.sh" "$helper" | head -10 >&2
      exit 1
    }
  else
    echo "could not locate the CODEX_STATUS_EOF markers in install.sh" >&2
    exit 1
  fi
fi

echo "Codex status helper regression tests passed"
