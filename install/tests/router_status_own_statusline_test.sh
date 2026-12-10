#!/usr/bin/env bash
# Regression tests for #2787: /router-status and `status` must keep working
# when Claude Code already has a statusline of its own. The installer cannot
# take the statusLine slot, so it must still install its helper (at a path that
# does not collide with a user script), a prompt hook and a Stop hook that
# records the last served model from the transcript.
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
hook_count() {
  local home="$1" event="$2" suffix="$3"
  jq --arg event "$event" --arg suffix "$suffix" \
    '[.hooks[$event][]?.hooks[]?.command | select(endswith("# weave-router-status-hook") and contains($suffix))] | length' \
    "$home/.claude/settings.json"
}

home="$work/home"
mkdir -p "$home/.claude"
printf '%s\n' '{"statusLine":{"type":"command","command":"echo my-own-statusline"}}' \
  >"$home/.claude/settings.json"
# A user-owned script at the conventional helper path, with the stale sidecar
# an old install leaves behind. Neither may be taken as proof of ownership.
mkdir -p "$home/.weave"
printf '%s\n' '#!/usr/bin/env bash' 'echo my-own-statusline' >"$home/.weave/cc-statusline.sh"
printf '%s\n' 'stale marker' >"$home/.weave/cc-statusline.sh.weave-router"

out="$(install "$home" --claude)"
helper="$home/.weave/weave-router-status.sh"
check "the installer leaves the user's statusline alone" \
  test "$(jq -r '.statusLine.command' "$home/.claude/settings.json")" = "echo my-own-statusline"
check "it says it is leaving the statusline alone" contains "$out" "Existing Claude Code statusline detected"
check "a stale ownership sidecar does not authorize overwriting the user's script" \
  contains "$(cat "$home/.weave/cc-statusline.sh")" "echo my-own-statusline"
check "the helper is installed at its own path" test -x "$helper"
check "it does not write the conventional helper path" \
  lacks "$(cat "$home/.weave/cc-statusline.sh")" "Claude Code statusline for the Weave Router"

check "the /router-status prompt hook is installed" \
  test "$(hook_count "$home" UserPromptSubmit "--prompt-hook")" = 1
check "the Stop turn recorder is installed" \
  test "$(hook_count "$home" Stop "--record-turn")" = 1
check "the hook command quotes the helper path" \
  contains "$(jq -r '[.hooks.UserPromptSubmit[0].hooks[0].command] | .[0]' "$home/.claude/settings.json")" \
  "'$helper' --prompt-hook"

# A real Claude Code Stop payload carries the session id and transcript path.
# The transcript's newest assistant message names the model the router served.
transcript="$work/session.jsonl"
printf '%s\n' \
  '{"type":"assistant","message":{"model":"claude-sonnet-4-5-20260101"}}' \
  >"$transcript"
printf '{"session_id":"sess-2787","transcript_path":"%s"}' "$transcript" \
  | run_env "$home" ANTHROPIC_BASE_URL=http://127.0.0.1:9 \
      bash "$helper" --record-turn

check "the Stop hook records the served model" \
  test "$(cat "$home/.cache/weave-router/claude-status/sess-2787.turn" 2>/dev/null)" = "served sonnet-4-5"

status_out="$(run_env "$home" bash "$installer" status --claude --quiet --non-interactive </dev/null 2>&1)"
check "status reports the last routed turn" contains "$status_out" "last routed turn"
check "status names the served model" contains "$status_out" "served sonnet-4-5"

# A truncated/malformed JSONL line must not stop the recorder from finding the
# newest assistant message.
transcript="$work/session-malformed.jsonl"
printf '%s\n' \
  '{"type":"assistant","message":{"model":"claude-opus-4-8"}}' \
  '{"type":"assistant","message":' \
  >"$transcript"
printf '{"session_id":"sess-malformed","transcript_path":"%s"}' "$transcript" \
  | run_env "$home" ANTHROPIC_BASE_URL=http://127.0.0.1:9 \
      bash "$helper" --record-turn
check "a malformed final transcript line does not hide the served model" \
  test "$(cat "$home/.cache/weave-router/claude-status/sess-malformed.turn" 2>/dev/null)" = "served opus-4-8"

# A model id is upstream-controlled data. A terminal control sequence in it
# must not reach the cache that status and /router-status print.
transcript="$work/session-escape.jsonl"
printf '%s\n' \
  '{"type":"assistant","message":{"model":"claude-opus-4-8\u001b]0;title\u0007"}}' \
  >"$transcript"
printf '{"session_id":"sess-escape","transcript_path":"%s"}' "$transcript" \
  | run_env "$home" ANTHROPIC_BASE_URL=http://127.0.0.1:9 \
      bash "$helper" --record-turn
escape_turn="$home/.cache/weave-router/claude-status/sess-escape.turn"
check "control characters are stripped from the recorded model" \
  bash -c '! LC_ALL=C grep -q "[[:cntrl:]]" "$1"' _ "$escape_turn"
check "the terminal title sequence is not stored" \
  bash -c '! grep -qF "]0;" "$1"' _ "$escape_turn"
check "sanitization keeps the model usable" \
  bash -c 'case "$(cat "$1")" in "served opus-4-8"*) exit 0 ;; *) exit 1 ;; esac' _ "$escape_turn"

# A newline in the model id must not split the one-line cache.
transcript="$work/session-newline.jsonl"
printf '%s\n' \
  '{"type":"assistant","message":{"model":"claude-opus-4-8\nserved evil"}}' \
  >"$transcript"
printf '{"session_id":"sess-newline","transcript_path":"%s"}' "$transcript" \
  | run_env "$home" ANTHROPIC_BASE_URL=http://127.0.0.1:9 \
      bash "$helper" --record-turn
newline_turn="$home/.cache/weave-router/claude-status/sess-newline.turn"
check "a newline in the model id cannot split the cache" \
  test "$(wc -l <"$newline_turn" | tr -d ' ')" = 1
check "the whole model survives on one line" \
  test "$(cat "$newline_turn")" = "served opus-4-8servedevil"

# A malformed transcript can carry a non-string model. A compact JSON object
# must not be decoded into a fabricated model id that status would print.
transcript="$work/session-nonstring.jsonl"
printf '%s\n' \
  '{"type":"assistant","message":{"model":{"name":"claude-opus-4-8"}}}' \
  >"$transcript"
printf '{"session_id":"sess-nonstring","transcript_path":"%s"}' "$transcript" \
  | run_env "$home" ANTHROPIC_BASE_URL=http://127.0.0.1:9 \
      bash "$helper" --record-turn
check "a non-string model is not recorded as a served model" \
  test ! -e "$home/.cache/weave-router/claude-status/sess-nonstring.turn"

hook_out="$(printf '{"session_id":"sess-2787","prompt":"/router-status"}' \
  | run_env "$home" ANTHROPIC_BASE_URL=http://127.0.0.1:9 \
      ANTHROPIC_CUSTOM_HEADERS='X-Weave-Router-Key: rk_test' \
      bash "$helper" --prompt-hook)"
reason="$(jq -r '.stopReason // empty' <<<"$hook_out" 2>/dev/null)"
check "/router-status answers without a model turn" \
  test "$(jq -r '.continue' <<<"$hook_out" 2>/dev/null)" = "false"
check "/router-status reports the recorded turn" contains "$reason" "This session: served sonnet-4-5"
check "/router-status no longer claims no turn happened" lacks "$reason" "No routed turn yet in this session."

# A newer Stop record beats an older statusline render.
printf '%s\n' 'served old-model' >"$home/.cache/weave-router/claude-status/sess-2787.line"
touch -t 197001010000 "$home/.cache/weave-router/claude-status/sess-2787.line"
hook_out="$(printf '{"session_id":"sess-2787","prompt":"/router-status"}' \
  | run_env "$home" ANTHROPIC_BASE_URL=http://127.0.0.1:9 \
      ANTHROPIC_CUSTOM_HEADERS='X-Weave-Router-Key: rk_test' \
      bash "$helper" --prompt-hook)"
reason="$(jq -r '.stopReason // empty' <<<"$hook_out" 2>/dev/null)"
check "/router-status prefers the newer Stop record over a stale render" \
  contains "$reason" "This session: served sonnet-4-5"
check "and does not show the stale render" lacks "$reason" "old-model"

# With routing off, a turn must not be recorded as routed.
printf '{"session_id":"sess-off","transcript_path":"%s"}' "$transcript" \
  | run_env "$home" ANTHROPIC_BASE_URL=https://api.anthropic.com \
      bash "$helper" --record-turn
check "direct Anthropic traffic is not recorded as a routed turn" \
  test ! -e "$home/.cache/weave-router/claude-status/sess-off.turn"

# An org that hid terminal surfaces must not leak the served model through the
# Stop cache (the hidden gate runs before anything is written).
slug="$(printf '%s' "$helper" | tr -c 'A-Za-z0-9._-' '_')"
printf '1' >"$home/.cache/weave-router/display-settings$slug"
printf '{"session_id":"sess-hidden","transcript_path":"%s"}' "$transcript" \
  | run_env "$home" ANTHROPIC_BASE_URL=http://127.0.0.1:9 \
      bash "$helper" --record-turn
check "hidden terminal surfaces do not record a turn" \
  test ! -e "$home/.cache/weave-router/claude-status/sess-hidden.turn"
rm -f "$home/.cache/weave-router/display-settings$slug"

# Reinstalling repairs its own hooks without duplicating them.
if install "$home" --claude >/dev/null; then
  check "a reinstall exits successfully" true
else
  check "a reinstall exits successfully" false
fi
check "a reinstall keeps one prompt hook" test "$(hook_count "$home" UserPromptSubmit "--prompt-hook")" = 1
check "a reinstall keeps one Stop recorder" test "$(hook_count "$home" Stop "--record-turn")" = 1

run_env "$home" bash "$(dirname "$installer")/uninstall.sh" --claude </dev/null >/dev/null 2>&1
check "uninstall removes the Stop recorder" test "$(hook_count "$home" Stop "--record-turn")" = 0
check "uninstall removes the prompt hook" test "$(hook_count "$home" UserPromptSubmit "--prompt-hook")" = 0
check "uninstall keeps the user's own statusline" \
  test "$(jq -r '.statusLine.command' "$home/.claude/settings.json")" = "echo my-own-statusline"
check "uninstall keeps the user's own helper-path script" \
  contains "$(cat "$home/.weave/cc-statusline.sh")" "echo my-own-statusline"
check "uninstall removes the router helper" test ! -e "$helper"

# If the helper path becomes user-owned, a reinstall must remove the hooks it
# previously wrote instead of leaving them to invoke the user's script.
home2="$work/home2"
mkdir -p "$home2/.claude"
printf '%s\n' '{"statusLine":{"type":"command","command":"echo my-own-statusline"}}' \
  >"$home2/.claude/settings.json"
install "$home2" --claude >/dev/null
helper2="$home2/.weave/weave-router-status.sh"
printf '%s\n' '#!/usr/bin/env bash' 'echo mine now' >"$helper2"
if install "$home2" --claude >/dev/null; then
  check "a reinstall over a user-owned helper exits successfully" true
else
  check "a reinstall over a user-owned helper exits successfully" false
fi
check "it removes the old prompt hook" test "$(hook_count "$home2" UserPromptSubmit "--prompt-hook")" = 0
check "it removes the old Stop recorder" test "$(hook_count "$home2" Stop "--record-turn")" = 0
check "it leaves the user's helper script alone" contains "$(cat "$helper2")" "echo mine now"

echo
if [ "$fail" -eq 0 ]; then
  echo "all $pass checks passed"
else
  echo "$fail of $((pass + fail)) checks failed"
  exit 1
fi
