#!/usr/bin/env bash
# Regression tests for #2787: /router-status and `status` must keep working
# when Claude Code already has a statusline of its own. The installer cannot
# take the statusLine slot, so it must still install the helper with its prompt
# hook and a Stop hook that records the last served model from the transcript.
set -uo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
installer="${INSTALLER:-$script_dir/../install.sh}"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/bin" "$work/tmp"

cat >"$work/bin/curl" <<'FAKE_CURL'
#!/usr/bin/env bash
prev=""
for arg; do [ "$prev" = -w ] && printf 200; prev="$arg"; done
exit 0
FAKE_CURL
chmod +x "$work/bin/curl"

pass=0
fail=0
check() {
  local name="$1"; shift
  if "$@"; then echo "  ok   $name"; pass=$((pass + 1)); else echo "  FAIL $name"; fail=$((fail + 1)); fi
}
contains() { case "$1" in *"$2"*) return 0 ;; *) return 1 ;; esac; }
lacks() { ! contains "$1" "$2"; }
run_env() {
  local home="$1"; shift
  env HOME="$home" XDG_CACHE_HOME="$home/.cache" TMPDIR="$work/tmp" \
    PATH="$work/bin:$PATH" NO_COLOR=1 "$@"
}
install() {
  local home="$1"; shift
  mkdir -p "$home"
  run_env "$home" WEAVE_ROUTER_KEY=rk_test bash "$installer" "$@" \
    --scope user --non-interactive --base-url http://127.0.0.1:9 </dev/null 2>&1
}

home="$work/home"
mkdir -p "$home/.claude"
printf '%s\n' '{"statusLine":{"type":"command","command":"echo my-own-statusline"}}' \
  >"$home/.claude/settings.json"

out="$(install "$home" --claude)"
check "the installer leaves the user's statusline alone" \
  test "$(jq -r '.statusLine.command' "$home/.claude/settings.json")" = "echo my-own-statusline"
check "it says it is leaving the statusline alone" contains "$out" "Existing Claude Code statusline detected"
check "the helper script is installed anyway" test -x "$home/.weave/cc-statusline.sh"

check "the /router-status prompt hook is installed" \
  test "$(jq '[.hooks.UserPromptSubmit[]?.hooks[]?.command | select(test("cc-statusline\\.sh\"? --prompt-hook( |$)"))] | length' "$home/.claude/settings.json")" = 1
check "the Stop turn recorder is installed" \
  test "$(jq '[.hooks.Stop[]?.hooks[]?.command | select(test("cc-statusline\\.sh\"? --record-turn( |$)"))] | length' "$home/.claude/settings.json")" = 1

# A real Claude Code Stop payload carries the session id and transcript path.
# The transcript's newest assistant message names the model the router served.
transcript="$work/session.jsonl"
printf '%s\n' \
  '{"type":"assistant","message":{"model":"claude-sonnet-4-5-20260101"}}' \
  >"$transcript"
printf '{"session_id":"sess-2787","transcript_path":"%s"}' "$transcript" \
  | run_env "$home" ANTHROPIC_BASE_URL=http://127.0.0.1:9 \
      bash "$home/.weave/cc-statusline.sh" --record-turn

check "the Stop hook records the served model" \
  test "$(cat "$home/.cache/weave-router/claude-status/sess-2787.turn" 2>/dev/null)" = "served sonnet-4-5"

status_out="$(run_env "$home" bash "$installer" status --claude --quiet --non-interactive </dev/null 2>&1)"
check "status reports the last routed turn" contains "$status_out" "last routed turn"
check "status names the served model" contains "$status_out" "served sonnet-4-5"

hook_out="$(printf '{"session_id":"sess-2787","prompt":"/router-status"}' \
  | run_env "$home" ANTHROPIC_BASE_URL=http://127.0.0.1:9 \
      ANTHROPIC_CUSTOM_HEADERS='X-Weave-Router-Key: rk_test' \
      bash "$home/.weave/cc-statusline.sh" --prompt-hook)"
reason="$(jq -r '.stopReason // empty' <<<"$hook_out" 2>/dev/null)"
check "/router-status answers without a model turn" \
  test "$(jq -r '.continue' <<<"$hook_out" 2>/dev/null)" = "false"
check "/router-status reports the recorded turn" contains "$reason" "This session: served sonnet-4-5"
check "/router-status no longer claims no turn happened" lacks "$reason" "No routed turn yet in this session."

# With routing off, a turn must not be recorded as routed.
printf '{"session_id":"sess-off","transcript_path":"%s"}' "$transcript" \
  | run_env "$home" ANTHROPIC_BASE_URL=https://api.anthropic.com \
      bash "$home/.weave/cc-statusline.sh" --record-turn
check "direct Anthropic traffic is not recorded as a routed turn" \
  test ! -e "$home/.cache/weave-router/claude-status/sess-off.turn"

# Reinstalling repairs its own hooks without duplicating them.
install "$home" --claude >/dev/null
check "a reinstall keeps one prompt hook" \
  test "$(jq '[.hooks.UserPromptSubmit[]?.hooks[]?.command | select(test("cc-statusline\\.sh\"? --prompt-hook( |$)"))] | length' "$home/.claude/settings.json")" = 1
check "a reinstall keeps one Stop recorder" \
  test "$(jq '[.hooks.Stop[]?.hooks[]?.command | select(test("cc-statusline\\.sh\"? --record-turn( |$)"))] | length' "$home/.claude/settings.json")" = 1

run_env "$home" bash "$(dirname "$installer")/uninstall.sh" --claude </dev/null >/dev/null 2>&1
check "uninstall removes the Stop recorder" \
  test "$(jq '[.hooks.Stop[]?.hooks[]?.command | select(test("cc-statusline\\.sh\"? --record-turn( |$)"))] | length' "$home/.claude/settings.json")" = 0
check "uninstall removes the prompt hook" \
  test "$(jq '[.hooks.UserPromptSubmit[]?.hooks[]?.command | select(test("cc-statusline\\.sh\"? --prompt-hook( |$)"))] | length' "$home/.claude/settings.json")" = 0
check "uninstall keeps the user's own statusline" \
  test "$(jq -r '.statusLine.command' "$home/.claude/settings.json")" = "echo my-own-statusline"

echo
if [ "$fail" -eq 0 ]; then
  echo "all $pass checks passed"
else
  echo "$fail of $((pass + fail)) checks failed"
  exit 1
fi
