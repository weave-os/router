#!/usr/bin/env bash
#
# Regression tests for install/cc-statusline.sh.
#
# Fully offline: every case points WEAVE_STATUSLINE_URL at a file:// copy under
# a temp dir, so no test ever reaches raw.githubusercontent.com. Run directly or
# via `make test-statusline`.
#
# Deliberately exercises the script through its real entrypoint (JSON on stdin,
# a transcript on disk) rather than sourcing individual functions — the bugs
# worth catching here live in the interaction between the rate-limit stamps, the
# forked download, and the pricing lookup.

set -uo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
statusline="$script_dir/../cc-statusline.sh"
[ -f "$statusline" ] || { echo "cannot find cc-statusline.sh at $statusline" >&2; exit 1; }

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

pass=0
fail=0

ok() { echo "  ok   $1"; pass=$((pass + 1)); }
no() { echo "  FAIL $1"; echo "         expected: $2"; echo "         actual:   $3"; fail=$((fail + 1)); }

check() { # check <name> <actual> <expected>
  if [ "$2" = "$3" ]; then ok "$1"; else no "$1" "$3" "$2"; fi
}

check_contains() { # check_contains <name> <haystack> <needle>
  case "$2" in
    *"$3"*) ok "$1" ;;
    *) no "$1" "output containing '$3'" "$2" ;;
  esac
}

check_not_contains() { # check_not_contains <name> <haystack> <needle>
  case "$2" in
    *"$3"*) no "$1" "output WITHOUT '$3'" "$2" ;;
    *) ok "$1" ;;
  esac
}

# The refresh runs in a forked subshell, so its effect lands asynchronously.
# Poll instead of sleeping a fixed amount, which would be both slower and
# flakier on a loaded CI runner.
wait_for() { # wait_for <timeout_seconds> <command...>
  local deadline=$(($(date +%s) + $1))
  shift
  until "$@" 2>/dev/null; do
    [ "$(date +%s)" -lt "$deadline" ] || return 1
    sleep 0.2
  done
}

# On a cold cache the periodic check fires too and would refresh the copy on its
# own, masking whether the price-miss path did anything. Pre-seeding its stamp
# puts it inside its interval so the miss path is the only thing that can act.
seed_periodic_stamp() { # seed_periodic_stamp <cache_home> <script_path>
  local dir="$1/weave-router"
  mkdir -p "$dir"
  : > "$dir/checked-at$(printf '%s' "$2" | tr -c 'A-Za-z0-9._-' '_')"
}

count_stamps() { # count_stamps <cache_home> [<name_filter>]
  local dir="$1/weave-router"
  [ -d "$dir" ] || { echo 0; return 0; }
  if [ -n "${2:-}" ]; then
    find "$dir" -type f -name "*$2*" | wc -l | tr -d ' '
  else
    find "$dir" -type f -name 'checked-at*' | wc -l | tr -d ' '
  fi
}

# wait_for re-invokes its argv on every poll, so a value that changes over time
# has to be recomputed inside the callee. Interpolating `$(...)` at the call site
# freezes it at its first value and the wait can only ever time out.
stamp_count_is() { # stamp_count_is <cache_home> <filter> <expected>
  [ "$(count_stamps "$1" "$2")" = "$3" ]
}

line_count_at_least() { # line_count_at_least <file> <n>
  [ "$(wc -l < "$1" | tr -d ' ')" -ge "$2" ]
}

# `wait_for` runs its argv, so a negated condition needs to be its own command.
not_a_dir() { # not_a_dir <path>
  [ ! -d "$1" ]
}

# curl must speak file:// for the offline fixtures to work. Fail loudly rather
# than silently skipping the download-dependent cases.
probe="$work/probe.txt"
echo probe > "$probe"
if ! curl -fsS "file://$probe" >/dev/null 2>&1; then
  echo "FATAL: this curl has no file:// support; cannot run offline refresh tests" >&2
  exit 1
fi

# ---------- fixtures ----------

# A transcript with one assistant turn routed to a model that IS priced, so the
# only variable across cases is whether the CC-side selection is priced.
transcript="$work/transcript.jsonl"
cat > "$transcript" <<'JSONL'
{"type":"user","message":{"role":"user","content":"hi"}}
{"type":"assistant","message":{"id":"msg_test_1","model":"deepseek/deepseek-v4-pro","usage":{"input_tokens":10000,"output_tokens":2000,"cache_creation_input_tokens":0,"cache_read_input_tokens":0}}}
JSONL

cache_transcript="$work/cache-transcript.jsonl"
cat > "$cache_transcript" <<'JSONL'
{"type":"assistant","message":{"id":"msg_cache_1","model":"gpt-5.4","usage":{"input_tokens":0,"output_tokens":0,"cache_creation_input_tokens":0,"cache_read_input_tokens":1000000}}}
JSONL

# "upstream" is the real script; "installed" copies are mutated per-case to
# simulate an older on-disk copy.
upstream="$work/upstream.sh"
cp "$statusline" "$upstream"

# Strip a model's price entries to simulate a copy written before that model
# shipped. PRICED_MODEL stays in the table; STALE_MODEL is removed.
STALE_MODEL="claude-opus-5"

make_installed() { # make_installed <dest> [stale]
  local dest="$1"
  mkdir -p "$(dirname "$dest")"
  if [ "${2:-}" = "stale" ]; then
    grep -v "\"$STALE_MODEL\":" "$upstream" > "$dest"
  else
    cp "$upstream" "$dest"
  fi
  chmod +x "$dest"
}

# Replace the generated price block with syntactically-valid bash holding
# invalid JSON, to prove the jq probe fails closed instead of looping.
make_installed_bad_prices() { # make_installed_bad_prices <dest>
  local dest="$1"
  mkdir -p "$(dirname "$dest")"
  awk '
    /^# BEGIN_GENERATED_PRICES$/ { print; print "prices='"'"'{ not valid json'"'"'"; skip = 1; next }
    /^# END_GENERATED_PRICES$/   { skip = 0 }
    !skip { print }
  ' "$upstream" > "$dest"
  chmod +x "$dest"
}

render() { # render <installed_script> <cache_home> <url> <model_id> [transcript]
  echo "{\"model\":{\"id\":\"$4\"},\"transcript_path\":\"${5-$transcript}\"}" \
    | XDG_CACHE_HOME="$2" WEAVE_STATUSLINE_URL="$3" bash "$1" 2>&1 \
    | sed 's/\x1b\[[0-9;]*m//g'
}

# ---------- cases ----------

echo "cc-statusline.sh"

# A transcript and a successful display-settings response establish neither the
# destination nor the serving outcome of the current inference request.
c="$work/routing-evidence"; mkdir -p "$c/cache"; make_installed "$c/cc.sh"
printf '{"hide_terminal_surfaces": false}' > "$c/display-settings.json"
for response_model in claude-sonnet-4-5 deepseek/deepseek-v4-pro; do
  jq -cn --arg model "$response_model" '{type:"assistant",message:{id:"msg_local",model:$model,usage:{input_tokens:1000,output_tokens:200,cache_read_input_tokens:3000,cache_creation_input_tokens:500}}}' > "$c/transcript.jsonl"
  out="$(WEAVE_STATUSLINE_UPDATE=0 WEAVE_ROUTER_KEY=rk_synthetic \
    WEAVE_ROUTER_BASE_URL="file://$c/display-settings.json" \
    render "$c/cc.sh" "$c/cache" "file://$upstream" claude-sonnet-4-5 "$c/transcript.jsonl")"
  check_not_contains "$response_model does not show a routing warning" "$out" "routing unverified"
  check_contains "$response_model has a clear response label" "$out" "served ${response_model#claude-}"
  check_not_contains "$response_model does not use transcript jargon" "$out" "transcript model:"
  check_not_contains "$response_model omits input/output token totals" "$out" " in / "
  check_not_contains "$response_model omits cache read totals" "$out" "cache read"
  check_not_contains "$response_model omits cache write totals" "$out" "cache write"
  check_not_contains "$response_model never states savings as exact" "$out" "saved \$"
  check_not_contains "$response_model does not imply a verified model swap" "$out" "←"
done

cat > "$c/pin.jsonl" <<'JSONL'
{"type":"assistant","message":{"id":"msg_ack","model":"weave-router","content":[{"type":"text","text":"force-model applied: claude-opus-4-7 (anthropic)"}]}}
{"type":"assistant","message":{"id":"msg_later","model":"claude-sonnet-4-5","usage":{"input_tokens":123,"output_tokens":456}}}
JSONL
out="$(WEAVE_STATUSLINE_UPDATE=0 WEAVE_ROUTER_KEY=rk_synthetic \
  WEAVE_ROUTER_BASE_URL="file://$c/display-settings.json" \
  render "$c/cc.sh" "$c/cache" "file://$upstream" claude-sonnet-4-5 "$c/pin.jsonl")"
check_not_contains "historical pin does not show a routing warning" "$out" "routing unverified"
check_contains "historical pin is labeled as historical" "$out" "last pin: claude-opus-4-7"
check_contains "historical pin does not replace the latest response model" "$out" "served sonnet-4-5"
check_not_contains "historical pin does not claim an active force" "$out" "[forced]"

# Control acknowledgments and rejected commands do not clear an acknowledged pin.
for ack in 'session id: synthetic-session' 'models this installation can be routed to' 'Feedback recorded' 'force-model rejected: provider is excluded'; do
  head -n 1 "$c/pin.jsonl" > "$c/control.jsonl"
  jq -cn --arg ack "$ack" '{type:"assistant",message:{model:"weave-router",content:[{type:"text",text:$ack}]}}' >> "$c/control.jsonl"
  out="$(WEAVE_STATUSLINE_UPDATE=0 WEAVE_STATUSLINE_CONTEXT=0 render "$c/cc.sh" "$c/cache" "file://$upstream" claude-sonnet-4-5 "$c/control.jsonl")"
  check_contains "$ack preserves the historical pin" "$out" "last pin: claude-opus-4-7"
done

# A partially written or corrupt JSONL record does not erase valid history.
for malformed_position in before after; do
  : > "$c/partial.jsonl"
  if [ "$malformed_position" = before ]; then printf 'not-json\n' >> "$c/partial.jsonl"; fi
  head -n 1 "$c/pin.jsonl" >> "$c/partial.jsonl"
  if [ "$malformed_position" = after ]; then printf '{"partial":\n' >> "$c/partial.jsonl"; fi
  out="$(WEAVE_STATUSLINE_UPDATE=0 WEAVE_STATUSLINE_CONTEXT=0 render "$c/cc.sh" "$c/cache" "file://$upstream" claude-sonnet-4-5 "$c/partial.jsonl")"
  check_contains "malformed line $malformed_position acknowledgment preserves history" "$out" "last pin: claude-opus-4-7"
done

for transition in unchanged applied cleared subagents malformed unsupported duplicate; do
  head -n 1 "$c/pin.jsonl" > "$c/typed.jsonl"
  case "$transition" in
    applied) envelope='{"version":1,"id":"11111111-2222-4333-8444-555555555555","command":"force_model","disposition":"accepted","pin":{"transition":"applied","model":"synthetic-model","provider":"synthetic"}}' ;;
    cleared) envelope='{"version":1,"id":"11111111-2222-4333-8444-555555555555","command":"force_model","disposition":"accepted","pin":{"transition":"cleared"}}' ;;
    subagents) envelope='{"version":1,"id":"11111111-2222-4333-8444-555555555555","command":"weave_subagents","disposition":"accepted","pin":{"transition":"cleared"}}' ;;
    malformed) envelope='{"version":1,"id":"bad","pin":{"transition":"cleared"}}' ;;
    unsupported) envelope='{"version":2,"id":"future","command":"force_model","disposition":"accepted","pin":{"transition":"cleared"}}' ;;
    *) envelope='{"version":1,"id":"11111111-2222-4333-8444-555555555555","command":"router_session","disposition":"accepted","pin":{"transition":"unchanged"}}' ;;
  esac
  jq -cn --argjson outcome "$envelope" '{type:"assistant",message:{model:"weave-router",router_command:$outcome,content:[{type:"text",text:"force-model cleared (contradictory prose)"}]}}' >> "$c/typed.jsonl"
  if [ "$transition" = duplicate ]; then
    jq -cn '{type:"assistant",message:{model:"weave-router",router_command:{version:1,id:"11111111-2222-4333-8444-555555555555",command:"force_model",disposition:"accepted",pin:{transition:"cleared"}},content:[]}}' >> "$c/typed.jsonl"
  fi
  out="$(WEAVE_STATUSLINE_UPDATE=0 WEAVE_STATUSLINE_CONTEXT=0 render "$c/cc.sh" "$c/cache" "file://$upstream" claude-sonnet-4-5 "$c/typed.jsonl")"
  case "$transition" in
    applied) check_contains "structured apply ignores prose" "$out" "last pin: synthetic-model" ;;
    cleared|subagents) check_not_contains "structured clear removes pin" "$out" "last pin:" ;;
    *) check_contains "$transition metadata preserves prior pin" "$out" "last pin: claude-opus-4-7" ;;
  esac
done
sed 's/force-model applied:/force-parent applied:/' "$c/pin.jsonl" > "$c/parent-pin.jsonl"
out="$(WEAVE_STATUSLINE_UPDATE=0 WEAVE_ROUTER_KEY=rk_synthetic \
  WEAVE_ROUTER_BASE_URL="file://$c/display-settings.json" \
  render "$c/cc.sh" "$c/cache" "file://$upstream" claude-sonnet-4-5 "$c/parent-pin.jsonl")"
check_contains "parent pin is shown in the statusline" "$out" "last pin: claude-opus-4-7"

printf '{"type":"assistant","message":{"model":"<synthetic>"}}\n' >> "$c/pin.jsonl"
out="$(WEAVE_STATUSLINE_UPDATE=0 WEAVE_ROUTER_KEY=rk_synthetic \
  WEAVE_ROUTER_BASE_URL="file://$c/display-settings.json" \
  render "$c/cc.sh" "$c/cache" "file://$upstream" claude-sonnet-4-5 "$c/pin.jsonl")"
check_contains "historical pin cannot mask a later failure" "$out" "last response failed"
check_not_contains "failed response does not show a routing warning" "$out" "routing unverified"

out="$(WEAVE_STATUSLINE_UPDATE=0 WEAVE_ROUTER_KEY=rk_synthetic \
  WEAVE_ROUTER_BASE_URL="file://$c/display-settings.json" \
  render "$c/cc.sh" "$c/cache" "file://$upstream" claude-sonnet-4-5 "$c/missing.jsonl")"
check_not_contains "missing transcript does not show a routing warning" "$out" "routing unverified"
check_contains "missing transcript labels the selected model" "$out" "you picked sonnet-4-5"
check_not_contains "missing transcript does not invent a response model" "$out" "served "

for transcript_state in empty malformed; do
  : > "$c/$transcript_state.jsonl"
  if [ "$transcript_state" = malformed ]; then printf 'not-json\n' > "$c/$transcript_state.jsonl"; fi
  out="$(WEAVE_STATUSLINE_UPDATE=0 WEAVE_ROUTER_KEY=rk_synthetic \
    WEAVE_ROUTER_BASE_URL="file://$c/display-settings.json" \
    render "$c/cc.sh" "$c/cache" "file://$upstream" claude-sonnet-4-5 "$c/$transcript_state.jsonl")"
  check_not_contains "$transcript_state transcript does not show a routing warning" "$out" "routing unverified"
  check_not_contains "$transcript_state transcript does not invent a price comparison" "$out" "this session"
  check_not_contains "$transcript_state transcript does not invent a response model" "$out" "served "
done

head -n 1 "$c/pin.jsonl" > "$c/ack.jsonl"
out="$(WEAVE_STATUSLINE_UPDATE=0 WEAVE_ROUTER_KEY=rk_synthetic \
  WEAVE_ROUTER_BASE_URL="file://$c/display-settings.json" \
  render "$c/cc.sh" "$c/cache" "file://$upstream" claude-sonnet-4-5 "$c/ack.jsonl")"
check_not_contains "control acknowledgement does not show a routing warning" "$out" "routing unverified"
check_contains "control acknowledgement is not labeled as an inference response" "$out" "control acknowledgement"
check_not_contains "control acknowledgement does not imply an active force" "$out" "[forced]"

cat > "$c/duplicate.jsonl" <<'JSONL'
{"type":"assistant","message":{"id":"msg_repeat","model":"claude-opus-5","content":[{"type":"text","text":"Synthetic response."}],"usage":{"input_tokens":10000,"output_tokens":2000}}}
{"type":"assistant","message":{"id":"msg_repeat","model":"claude-opus-5","content":[{"type":"text","text":"Another synthetic block."}],"usage":{"input_tokens":10000,"output_tokens":2000}}}
JSONL
out="$(WEAVE_STATUSLINE_UPDATE=0 WEAVE_ROUTER_KEY=rk_synthetic \
  WEAVE_ROUTER_BASE_URL="file://$c/display-settings.json" \
  render "$c/cc.sh" "$c/cache" "file://$upstream" deepseek/deepseek-v4-pro "$c/duplicate.jsonl")"
check_contains "more expensive transcript preserves a signed comparison" "$out" "cost ~\$0.08 more than deepseek/deepseek-v4-pro this session"
check_not_contains "content-block copies do not display token totals" "$out" " in / "

jq -c '.message.usage = {input_tokens:100,output_tokens:20}' "$c/duplicate.jsonl" > "$c/tiny-difference.jsonl"
out="$(WEAVE_STATUSLINE_UPDATE=0 WEAVE_ROUTER_KEY=rk_synthetic \
  WEAVE_ROUTER_BASE_URL="file://$c/display-settings.json" \
  render "$c/cc.sh" "$c/cache" "file://$upstream" deepseek/deepseek-v4-pro "$c/tiny-difference.jsonl")"
check_contains "sub-cent negative comparison keeps its sign" "$out" "cost <\$0.01 more than deepseek/deepseek-v4-pro this session"

# Pin the hypothetical price comparison independently of routing verification.
c="$work/c1"; mkdir -p "$c/cache"; make_installed "$c/cc.sh"
out="$(render "$c/cc.sh" "$c/cache" "file://$upstream" "$STALE_MODEL")"
check_contains "priced selection reports the estimated difference" "$out" "saved ~\$0.08 this session"
check_contains "priced selection still names the routed model" "$out" "deepseek/deepseek-v4-pro"
check "priced selection writes no miss stamp" "$(count_stamps "$c/cache" .miss.)" 0

for sentinel_model in '<synthetic>' weave-router; do
  jq -cn --arg model "$sentinel_model" '{type:"assistant",message:{id:"msg_control",model:$model,usage:{input_tokens:5000,output_tokens:3000}}}' > "$c/sentinel.jsonl"
  cat "$transcript" >> "$c/sentinel.jsonl"
  out="$(WEAVE_STATUSLINE_UPDATE=0 render "$c/cc.sh" "$c/cache" "file://$upstream" "$STALE_MODEL" "$c/sentinel.jsonl")"
  check_contains "$sentinel_model does not poison later inference estimates" "$out" "saved ~\$0.08 this session"
  check_not_contains "$sentinel_model followed by inference does not display token totals" "$out" " in / "
  check_not_contains "$sentinel_model followed by inference does not show a routing warning" "$out" "routing unverified"

  head -n 1 "$c/sentinel.jsonl" > "$c/sentinel-only.jsonl"
  out="$(WEAVE_STATUSLINE_UPDATE=0 render "$c/cc.sh" "$c/cache" "file://$upstream" "$STALE_MODEL" "$c/sentinel-only.jsonl")"
  check_not_contains "$sentinel_model alone does not invent an estimate" "$out" "this session"
  check_not_contains "$sentinel_model alone does not count as inference tokens" "$out" " in / "
done

jq -c 'select(.type == "assistant") | .message.model = "model-nobody-prices"' "$transcript" > "$c/unpriced.jsonl"
out="$(WEAVE_STATUSLINE_UPDATE=0 render "$c/cc.sh" "$c/cache" "file://$upstream" model-nobody-prices "$c/unpriced.jsonl")"
check_not_contains "same unpriced model does not invent a zero comparison" "$out" "this session"
check_contains "same unpriced model still names the response model" "$out" "served model-nobody-prices"
check_not_contains "same unpriced model does not display token totals" "$out" " in / "

cat "$transcript" >> "$c/unpriced.jsonl"
out="$(WEAVE_STATUSLINE_UPDATE=0 render "$c/cc.sh" "$c/cache" "file://$upstream" "$STALE_MODEL" "$c/unpriced.jsonl")"
check_not_contains "unpriced inference still prevents a session estimate" "$out" "this session"

out="$(WEAVE_STATUSLINE_UPDATE=0 render "$c/cc.sh" "$c/cache" "file://$upstream" deepseek/deepseek-v4-pro)"
check_contains "same priced model retains a zero comparison" "$out" "no savings yet this session"

# Cache-heavy routes must price each side with its own catalog multiplier.
c="$work/c-cache"; mkdir -p "$c/cache"; make_installed "$c/cc.sh"
out="$(render "$c/cc.sh" "$c/cache" "file://$upstream" "gpt-5.4-pro" "$cache_transcript")"
check_contains "cache reads use per-model multipliers" "$out" "saved ~\$29.75 this session"

# Default invocation must perform no background refresh and write no stamps.
c="$work/c-default-off"; mkdir -p "$c/cache"; make_installed "$c/cc.sh" stale
out="$(env -u WEAVE_STATUSLINE_UPDATE -u WEAVE_COMMANDS_UPDATE \
  XDG_CACHE_HOME="$c/cache" WEAVE_STATUSLINE_URL="file://$upstream" \
  bash "$c/cc.sh" <<< "{\"model\":{\"id\":\"$STALE_MODEL\"},\"transcript_path\":\"$transcript\"}" 2>&1)"
sleep 0.5
check "default invocation writes no stamps" "$(count_stamps "$c/cache")" 0
if grep -q "\"$STALE_MODEL\":" "$c/cc.sh"; then
  no "default invocation does not refresh the on-disk copy" "still stale" "refreshed"
else
  ok "default invocation does not refresh the on-disk copy"
fi

# The bug this path exists for: when opted in, an unpriced selection restores
# the missing comparison instead of waiting out the interval.
c="$work/c2"; mkdir -p "$c/cache"; make_installed "$c/cc.sh" stale
seed_periodic_stamp "$c/cache" "$c/cc.sh"
out="$(WEAVE_STATUSLINE_UPDATE=1 render "$c/cc.sh" "$c/cache" "file://$upstream" "$STALE_MODEL")"
check_not_contains "unpriced selection does not invent a price comparison" "$out" "this session"
if wait_for 20 grep -q "\"$STALE_MODEL\":" "$c/cc.sh"; then
  ok "unpriced selection refreshes the on-disk copy"
  out="$(WEAVE_STATUSLINE_UPDATE=1 render "$c/cc.sh" "$c/cache" "file://$upstream" "$STALE_MODEL")"
  check_contains "next turn reports the estimated difference" "$out" "saved ~\$0.08 this session"
else
  no "unpriced selection refreshes the on-disk copy" "price entries restored" "still missing after 20s"
fi

# Regression: a transient download failure must not consume the retry interval.
# Before the retry_on_fail flag this left the user on $0.00 for a full 7 days.
c="$work/c3"; mkdir -p "$c/cache"; make_installed "$c/cc.sh" stale
seed_periodic_stamp "$c/cache" "$c/cc.sh"
WEAVE_STATUSLINE_UPDATE=1 render "$c/cc.sh" "$c/cache" "file://$work/does-not-exist.sh" "$STALE_MODEL" >/dev/null
if wait_for 20 stamp_count_is "$c/cache" .miss. 0; then
  ok "failed download does not consume the retry interval"
else
  no "failed download does not consume the retry interval" "miss stamp removed" "stamp still present"
fi
out="$(WEAVE_STATUSLINE_UPDATE=1 render "$c/cc.sh" "$c/cache" "file://$upstream" "$STALE_MODEL")"
if wait_for 20 grep -q "\"$STALE_MODEL\":" "$c/cc.sh"; then
  ok "retry after a failed download heals the copy"
else
  no "retry after a failed download heals the copy" "price entries restored" "still missing"
fi

# A syntactically invalid payload must be rejected by bash -n and never replace
# the installed script.
c="$work/c3b"; mkdir -p "$c/cache"; make_installed "$c/cc.sh" stale
bad_upstream="$c/bad-upstream.sh"
{
  printf '%s\n' '#!/usr/bin/env bash'
  awk 'BEGIN { while (i++ < 40) print "# padding padding padding padding padding padding" }'
  printf '%s\n' 'if then fi ('
} > "$bad_upstream"
seed_periodic_stamp "$c/cache" "$c/cc.sh"
WEAVE_STATUSLINE_UPDATE=1 render "$c/cc.sh" "$c/cache" "file://$bad_upstream" "$STALE_MODEL" >/dev/null
if wait_for 20 stamp_count_is "$c/cache" .miss. 0; then
  ok "syntactically invalid payload fails validation and drops retry stamp"
else
  no "syntactically invalid payload fails validation and drops retry stamp" "miss stamp removed" "stamp still present"
fi
if bash -n "$c/cc.sh" 2>/dev/null && ! grep -Fq 'if then fi (' "$c/cc.sh"; then
  ok "syntactically invalid payload does not replace the installed script"
else
  no "syntactically invalid payload does not replace the installed script" "original script intact" "corrupted"
fi

# Cost guardrail: a model nothing will ever price must not download per turn.
c="$work/c4"; mkdir -p "$c/cache"; make_installed "$c/cc.sh"
for _ in 1 2 3 4 5; do
  WEAVE_STATUSLINE_UPDATE=1 render "$c/cc.sh" "$c/cache" "file://$upstream" "model-nobody-prices" >/dev/null
done
sleep 1
check "never-priced model refreshes at most once per interval" \
  "$(count_stamps "$c/cache" .miss.)" 1
check "miss stamp does not replace the periodic stamp" \
  "$(count_stamps "$c/cache")" 2

# On a cold cache the periodic check and the pricing-miss retry both fire in one
# invocation. They must not share a download path: concurrent curl -o plus mv on
# one temp file can install a truncated script, and a syntax-broken statusline
# can never self-heal because it cannot run its own refresh.
c="$work/c4b"; mkdir -p "$c/cache" "$c/bin"; make_installed "$c/cc.sh" stale
# Resolve curl before the shim dir shadows it, and delegate through that. A
# hardcoded /usr/bin/curl would silently fail its downloads wherever curl lives
# elsewhere, leaving the -o log populated but no refresh actually performed.
real_curl="$(command -v curl)"
cat > "$c/bin/curl" <<'SHIM'
#!/usr/bin/env bash
# Record each download target, then delegate to the real curl.
args=("$@")
for i in "${!args[@]}"; do
  if [ "${args[$i]}" = "-o" ]; then echo "${args[$((i + 1))]}" >> "$WEAVE_TEST_CURL_LOG"; fi
done
exec "$WEAVE_TEST_REAL_CURL" "$@"
SHIM
chmod +x "$c/bin/curl"
curl_log="$c/targets.log"; : > "$curl_log"
echo "{\"model\":{\"id\":\"$STALE_MODEL\"},\"transcript_path\":\"$transcript\"}" \
  | PATH="$c/bin:$PATH" WEAVE_TEST_CURL_LOG="$curl_log" WEAVE_TEST_REAL_CURL="$real_curl" \
    XDG_CACHE_HOME="$c/cache" WEAVE_STATUSLINE_UPDATE=1 WEAVE_STATUSLINE_URL="file://$upstream" \
    bash "$c/cc.sh" >/dev/null 2>&1
wait_for 20 line_count_at_least "$curl_log" 2
downloads="$(wc -l < "$curl_log" | tr -d ' ')"
distinct="$(sort -u "$curl_log" | wc -l | tr -d ' ')"
check "cold cache fires both the periodic and price-miss refresh" "$downloads" 2
check "concurrent refreshes use distinct temp files" "$distinct" "$downloads"
# Counting -o targets alone would pass even if every download failed, so assert
# the refresh landed and left a script that still parses — a corrupt one is the
# actual consequence of sharing the temp path.
if wait_for 20 grep -q "\"$STALE_MODEL\":" "$c/cc.sh"; then
  ok "concurrent refreshes actually install the new script"
else
  no "concurrent refreshes actually install the new script" "price entries restored" "still missing"
fi
if bash -n "$c/cc.sh" 2>/dev/null; then
  ok "script surviving concurrent refreshes still parses"
else
  no "script surviving concurrent refreshes still parses" "valid bash" "syntax error"
fi

# Malformed pricing must fail closed: no crash, no refresh loop.
c="$work/c5"; mkdir -p "$c/cache"; make_installed_bad_prices "$c/cc.sh"
out="$(WEAVE_STATUSLINE_UPDATE=1 render "$c/cc.sh" "$c/cache" "file://$upstream" "$STALE_MODEL")"
check_contains "malformed prices still render the routed model" "$out" "deepseek/deepseek-v4-pro"
check_not_contains "malformed prices do not invent a price comparison" "$out" "this session"
sleep 1
check "malformed prices trigger no refresh" "$(count_stamps "$c/cache" .miss.)" 0

# Sentinels are not models and can never be priced; refreshing on them would
# download once per sentinel forever.
for sentinel in "?" "failure" "weave-router" "weave-auto" "weave-auto[1m]"; do
  c="$work/c6-$(printf '%s' "$sentinel" | tr -c 'A-Za-z0-9' '_')"
  mkdir -p "$c/cache"; make_installed "$c/cc.sh" stale
  WEAVE_STATUSLINE_UPDATE=1 render "$c/cc.sh" "$c/cache" "file://$upstream" "$sentinel" >/dev/null
  sleep 0.5
  check "sentinel '$sentinel' triggers no refresh" "$(count_stamps "$c/cache" .miss.)" 0
done

# Opt-out must suppress every network path, including the miss-triggered one.
c="$work/c7"; mkdir -p "$c/cache"; make_installed "$c/cc.sh" stale
echo "{\"model\":{\"id\":\"$STALE_MODEL\"},\"transcript_path\":\"$transcript\"}" \
  | XDG_CACHE_HOME="$c/cache" WEAVE_STATUSLINE_UPDATE=0 \
    WEAVE_STATUSLINE_URL="file://$upstream" bash "$c/cc.sh" >/dev/null 2>&1
sleep 0.5
check "WEAVE_STATUSLINE_UPDATE=0 writes no stamps" "$(count_stamps "$c/cache")" 0

# A missing transcript is normal on a fresh session.
c="$work/c8"; mkdir -p "$c/cache"; make_installed "$c/cc.sh"
echo "{\"model\":{\"id\":\"$STALE_MODEL\"}}" \
  | XDG_CACHE_HOME="$c/cache" WEAVE_STATUSLINE_URL="file://$upstream" \
    bash "$c/cc.sh" >/dev/null 2>&1
check "missing transcript exits 0" "$?" 0

# ---------- slash-command refresh ----------
#
# The wrappers under <install>/.claude/commands/ have no other refresh point —
# the statusline is the only thing Claude Code runs every turn. Same offline
# technique: a file:// "upstream" commands dir the fixtures mutate per case.

commands_upstream="$work/commands-upstream"
mkdir -p "$commands_upstream"
cp "$script_dir/../commands"/*.md "$commands_upstream/"

# Lay out a user-scope install: statusline under .weave/, wrappers under
# .claude/commands/, and a seeded baseline (what install.sh writes) holding the
# unrendered canonical bodies.
make_command_install() { # make_command_install <root> <cache_home> [scope_args]
  local root="$1" cache="$2" scope_args="${3:-}" name body
  local statusline_dir="$root/.weave"
  [ "$scope_args" != " --scope project" ] || statusline_dir="$root/.claude"
  mkdir -p "$statusline_dir" "$root/.claude/commands"
  cp "$upstream" "$statusline_dir/cc-statusline.sh"
  chmod +x "$statusline_dir/cc-statusline.sh"
  local baseline
  baseline="$cache/weave-router/commands$(printf '%s' "$(cd "$root/.claude/commands" && pwd -P)" | tr -c 'A-Za-z0-9._-' '_')"
  mkdir -p "$baseline"
  for name in "$script_dir/../commands"/*.md; do
    body="$(cat "$name")"
    rendered="${body//\{\{SCOPE\}\}/$scope_args}"
    printf '%s\n' "$rendered" >"$root/.claude/commands/$(basename "$name")"
    printf 'weave-router managed command: %s\n%s\n' "$(basename "$name" .md)" "$rendered" \
      >"$root/.claude/commands/$(basename "$name").weave-router"
    cp "$name" "$baseline/$(basename "$name")"
  done
}

# Background command sync is opt-in and requires both WEAVE_STATUSLINE_UPDATE=1
# and WEAVE_COMMANDS_UPDATE=1. Point the script's own refresh at the same
# offline fixture — it lands as a content no-op.
sync_commands() { # sync_commands <root> <cache_home> <commands_url_base>
  local statusline="$1/.weave/cc-statusline.sh"
  [ ! -f "$1/.claude/cc-statusline.sh" ] || statusline="$1/.claude/cc-statusline.sh"
  echo "{\"model\":{\"id\":\"$STALE_MODEL\"},\"transcript_path\":\"$transcript\"}" \
    | XDG_CACHE_HOME="$2" WEAVE_STATUSLINE_UPDATE=1 WEAVE_COMMANDS_UPDATE=1 \
      WEAVE_STATUSLINE_URL="file://$upstream" WEAVE_COMMANDS_URL_BASE="$3" \
      bash "$statusline" >/dev/null 2>&1
}

# An upstream wrapper change reaches an untouched install.
c="$work/cmd1"; mkdir -p "$c/cache"; make_command_install "$c/root" "$c/cache"
printf '%s\n' '---' 'description: refreshed fm.' '---' '' "/force-model \$ARGUMENTS" \
  >"$commands_upstream/fm.md"
sync_commands "$c/root" "$c/cache" "file://$commands_upstream"
if wait_for 20 grep -q 'refreshed fm.' "$c/root/.claude/commands/fm.md"; then
  ok "an upstream wrapper change reaches the install"
else
  no "an upstream wrapper change reaches the install" "refreshed body" "$(cat "$c/root/.claude/commands/fm.md")"
fi
check "a refreshed wrapper has no ownership marker" "" \
  "$(grep -F '<!-- weave-router managed command:' "$c/root/.claude/commands/fm.md" || true)"

# A wrapper the user edited is theirs. Overwriting it is the one unrecoverable
# mistake here, so the baseline comparison must veto the swap.
c="$work/cmd2"; mkdir -p "$c/cache"; make_command_install "$c/root" "$c/cache"
printf '%s\n' 'MY OWN WRAPPER' >"$c/root/.claude/commands/rf.md"
printf '%s\n' '---' 'description: refreshed rf.' '---' '' "/router-feedback \$ARGUMENTS" \
  >"$commands_upstream/rf.md"
sync_commands "$c/root" "$c/cache" "file://$commands_upstream"
sleep 1
check "a user-edited wrapper is never overwritten" \
  "$(cat "$c/root/.claude/commands/rf.md")" "MY OWN WRAPPER"

# A project-scope install writes wrappers straight into the repo's own
# .claude/commands/ and (unlike cc-statusline.sh) does not gitignore them, so a
# git-tracked wrapper must never be rewritten by the unattended weekly refresh —
# that would surface as unexplained dirty files in someone's working tree.
c="$work/cmd2b"; mkdir -p "$c/cache"; make_command_install "$c/root" "$c/cache"
( cd "$c/root" && git init -q . && git add .claude/commands/fm.md && git commit -q -m "commit wrappers" )
before="$(cat "$c/root/.claude/commands/fm.md")"
printf '%s\n' '---' 'description: refreshed fm again.' '---' '' "/force-model \$ARGUMENTS" \
  >"$commands_upstream/fm.md"
sync_commands "$c/root" "$c/cache" "file://$commands_upstream"
sleep 1
check "a git-tracked wrapper is never overwritten" \
  "$(cat "$c/root/.claude/commands/fm.md")" "$before"

# The router-* wrappers bake this install's scope into their npx line. A
# refresh that dropped it would point a project install's toggle at the
# user-scope config — silently flipping the wrong install.
weave_expected_command() {
  local template
  template="$(cat "$1")"
  printf '%s' "${template//\{\{SCOPE\}\}/$2}"
}
sed 's/^description:.*/description: refreshed off./' "$script_dir/../commands/router-off.md" \
  >"$commands_upstream/router-off.md"
for previous_format in legacy hardened explicit-dir; do
  c="$work/cmd3-$previous_format"
  command_root="$c/root"
  scope_args=" --scope project"
  if [ "$previous_format" = explicit-dir ]; then
    command_root="$c/root with spaces"
    scope_args=" --dir $(printf '%q' "$command_root")"
  fi
  make_command_install "$command_root" "$c/cache" "$scope_args"
  installed_off="$command_root/.claude/commands/router-off.md"
  if [ "$previous_format" = legacy ]; then
    baseline="$c/cache/weave-router/commands$(printf '%s' "$(cd "$(dirname "$installed_off")" && pwd -P)" | tr -c 'A-Za-z0-9._-' '_')"
    # shellcheck disable=SC2016 # Preserve the literal command template for scope rendering.
    printf '%s\n' '---' 'description: legacy off.' '---' '' '`npx @workweave/router off --claude{{SCOPE}}`' \
      >"$baseline/router-off.md"
    sed "s/{{SCOPE}}/$scope_args/" "$baseline/router-off.md" >"$installed_off"
  fi
  sync_commands "$command_root" "$c/cache" "file://$commands_upstream"
  if wait_for 20 grep -q 'refreshed off.' "$installed_off"; then
    check "refreshed $previous_format router-off keeps this install's scope" \
      "$(cat "$installed_off")" "$(weave_expected_command "$commands_upstream/router-off.md" "$scope_args")"
  else
    no "refreshed $previous_format router-off keeps this install's scope" "refreshed body" "not refreshed"
  fi
done

# A tracked custom wrapper must not affect the refresh of other commands.
c="$work/cmd3-tracked-off"
make_command_install "$c/root" "$c/cache" " --scope project"
printf '%s\n' 'Custom router-off command' >"$c/root/.claude/commands/router-off.md"
git -C "$c/root" init -q
git -C "$c/root" add .claude/commands/router-off.md
sed 's/^description:.*/description: refreshed on./' "$script_dir/../commands/router-on.md" \
  >"$commands_upstream/router-on.md"
sync_commands "$c/root" "$c/cache" "file://$commands_upstream"
installed_on="$c/root/.claude/commands/router-on.md"
if wait_for 20 grep -q 'refreshed on.' "$installed_on"; then
  check "a tracked router-off does not block router-on refresh" \
    "$(cat "$installed_on")" "$(weave_expected_command "$commands_upstream/router-on.md" " --scope project")"
else
  no "a tracked router-off does not block router-on refresh" "refreshed body" "not refreshed"
fi
check "the tracked router-off command stays intact" "Custom router-off command" \
  "$(cat "$c/root/.claude/commands/router-off.md")"

# A 404 (or any HTML error page) must never land as a slash command.
c="$work/cmd4"; mkdir -p "$c/cache"; make_command_install "$c/root" "$c/cache"
before="$(cat "$c/root/.claude/commands/fm.md")"
sync_commands "$c/root" "$c/cache" "file://$work/no-such-commands-dir"
sleep 1
check "a failed fetch leaves the installed wrapper alone" \
  "$(cat "$c/root/.claude/commands/fm.md")" "$before"

# A wrapper the user uninstalled must stay uninstalled — resurrecting it is a
# surprise, and the refresh has no way to know it was ever wanted.
c="$work/cmd5"; mkdir -p "$c/cache"; make_command_install "$c/root" "$c/cache"
rm -f "$c/root/.claude/commands/ufm.md"
sync_commands "$c/root" "$c/cache" "file://$commands_upstream"
sleep 1
if [ -e "$c/root/.claude/commands/ufm.md" ]; then
  no "a removed wrapper is not resurrected" "still absent" "file re-created"
else
  ok "a removed wrapper is not resurrected"
fi

# Default invocation (neither flag set) must not refresh wrappers or write stamps.
c="$work/cmd6-default"; mkdir -p "$c/cache"; make_command_install "$c/root" "$c/cache"
before="$(cat "$c/root/.claude/commands/fm.md")"
echo "{\"model\":{\"id\":\"$STALE_MODEL\"},\"transcript_path\":\"$transcript\"}" \
  | env -u WEAVE_STATUSLINE_UPDATE -u WEAVE_COMMANDS_UPDATE \
    XDG_CACHE_HOME="$c/cache" WEAVE_STATUSLINE_URL="file://$upstream" \
    WEAVE_COMMANDS_URL_BASE="file://$commands_upstream" \
    bash "$c/root/.weave/cc-statusline.sh" >/dev/null 2>&1
sleep 1
check "default invocation suppresses the wrapper refresh" \
  "$(cat "$c/root/.claude/commands/fm.md")" "$before"
check "default invocation writes no command sync stamps" \
  "$(count_stamps "$c/cache")" 0

# Opt-out has to cover this path too, not just the script's own refresh.
c="$work/cmd6"; mkdir -p "$c/cache"; make_command_install "$c/root" "$c/cache"
before="$(cat "$c/root/.claude/commands/fm.md")"
echo "{\"model\":{\"id\":\"$STALE_MODEL\"},\"transcript_path\":\"$transcript\"}" \
  | XDG_CACHE_HOME="$c/cache" WEAVE_STATUSLINE_UPDATE=1 WEAVE_STATUSLINE_URL="file://$upstream" WEAVE_COMMANDS_UPDATE=0 \
    WEAVE_COMMANDS_URL_BASE="file://$commands_upstream" \
    bash "$c/root/.weave/cc-statusline.sh" >/dev/null 2>&1
sleep 1
check "WEAVE_COMMANDS_UPDATE=0 suppresses the wrapper refresh" \
  "$(cat "$c/root/.claude/commands/fm.md")" "$before"

# The master kill switch has to cover the wrapper refresh too, not just the
# script's own — a user who opted out of one network path opted out of both.
c="$work/cmd7"; mkdir -p "$c/cache"; make_command_install "$c/root" "$c/cache"
before="$(cat "$c/root/.claude/commands/fm.md")"
echo "{\"model\":{\"id\":\"$STALE_MODEL\"},\"transcript_path\":\"$transcript\"}" \
  | XDG_CACHE_HOME="$c/cache" WEAVE_STATUSLINE_UPDATE=0 WEAVE_COMMANDS_UPDATE=1 \
    WEAVE_COMMANDS_URL_BASE="file://$commands_upstream" \
    bash "$c/root/.weave/cc-statusline.sh" >/dev/null 2>&1
sleep 1
check "WEAVE_STATUSLINE_UPDATE=0 suppresses the wrapper refresh too" \
  "$(cat "$c/root/.claude/commands/fm.md")" "$before"

# ---------- org "hide terminal surfaces" gate ----------
#
# The gate decides from a per-install cache file only; the network fetch runs
# in a detached background refresh that repopulates the cache for the NEXT
# invocation, and a missing or stale cache fails open. These cases stub
# GET /v1/display-settings via the file:// seam: WEAVE_ROUTER_BASE_URL or the
# install's ANTHROPIC_BASE_URL accepts a file:// URL, which curl reads as the
# response body, exercising the full parse-and-decide path without a network.
# The key just needs to be present and non-empty for the refresh to proceed.
#
# write_install <base> <scope:user|project> <key> <url> — lay down a statusline
# copy plus the settings.json/settings.local.json the gate reads, in the layout
# the installer uses for that scope.
write_install() { # write_install <base> <scope> <key> <display_settings_url>
  local base="$1" scope="$2" key="$3" url="$4"
  if [ "$scope" = "user" ]; then
    mkdir -p "$base/.weave" "$base/.claude"
    cp "$upstream" "$base/.weave/cc-statusline.sh"
    cat > "$base/.claude/settings.json" <<EOF
{"env":{"ANTHROPIC_BASE_URL":"$url","ANTHROPIC_CUSTOM_HEADERS":"X-Weave-Router-Key: $key"}}
EOF
    chmod +x "$base/.weave/cc-statusline.sh"
  else
    mkdir -p "$base/.claude"
    cp "$upstream" "$base/.claude/cc-statusline.sh"
    cat > "$base/.claude/settings.json" <<EOF
{"env":{"ANTHROPIC_BASE_URL":"$url"}}
EOF
    cat > "$base/.claude/settings.local.json" <<EOF
{"env":{"ANTHROPIC_CUSTOM_HEADERS":"X-Weave-Router-Key: $key"}}
EOF
    chmod +x "$base/.claude/cc-statusline.sh"
  fi
}

# gate_cache <cache_home> <script> — the cache file the gate reads/writes for
# this install (mirrors the slug derivation in cc-statusline.sh).
gate_cache() {
  echo "$1/weave-router/display-settings$(printf '%s' "$2" | tr -c 'A-Za-z0-9._-' '_')"
}

# Hidden org goes blank even on a cold cache: the first run waits for the
# background refresh to cache hide=true, and the second run decides from it.
c="$work/g1"; mkdir -p "$c/proj/.claude" "$c/cache"
printf '{"hide_terminal_surfaces": true}' > "$c/ds.json"
write_install "$c/proj" project "rk_proj_hidden" "file://$c/ds.json"
cache_file="$(gate_cache "$c/cache" "$c/proj/.claude/cc-statusline.sh")"
out="$(echo "{\"model\":{\"id\":\"$STALE_MODEL\"},\"transcript_path\":\"$transcript\"}" \
  | XDG_CACHE_HOME="$c/cache" WEAVE_STATUSLINE_UPDATE=0 WEAVE_COMMANDS_UPDATE=0 HOME="$c/home" \
    WEAVE_ROUTER_BASE_URL='' ANTHROPIC_BASE_URL='' WEAVE_ROUTER_KEY='' ANTHROPIC_CUSTOM_HEADERS='' \
    bash "$c/proj/.claude/cc-statusline.sh" 2>&1)"
check "cold-cache hidden org renders a blank statusline" "$out" ""
wait_for 5 test -f "$cache_file"
check "background refresh caches the hidden setting" "$(cat "$cache_file" 2>/dev/null)" "1"
out="$(echo "{\"model\":{\"id\":\"$STALE_MODEL\"},\"transcript_path\":\"$transcript\"}" \
  | XDG_CACHE_HOME="$c/cache" WEAVE_STATUSLINE_UPDATE=0 WEAVE_COMMANDS_UPDATE=0 HOME="$c/home" \
    WEAVE_ROUTER_BASE_URL='' ANTHROPIC_BASE_URL='' WEAVE_ROUTER_KEY='' ANTHROPIC_CUSTOM_HEADERS='' \
    bash "$c/proj/.claude/cc-statusline.sh" 2>&1)"
check "project-scope hidden org renders a blank statusline" "$out" ""

# The same project install must NOT fall back to the user-scope key: with a
# hidden project org but a visible user org in $HOME, the refresh caches from
# the project key ("1"), not the user key ("0"), and the statusline goes blank.
c="$work/g2"; mkdir -p "$c/proj/.claude" "$c/home/.claude" "$c/cache"
printf '{"hide_terminal_surfaces": true}' > "$c/ds_proj.json"
printf '{"hide_terminal_surfaces": false}' > "$c/ds_user.json"
write_install "$c/proj" project "rk_proj_hidden" "file://$c/ds_proj.json"
write_install "$c/home" user "rk_user_visible" "file://$c/ds_user.json"
cache_file="$(gate_cache "$c/cache" "$c/proj/.claude/cc-statusline.sh")"
echo "{\"model\":{\"id\":\"$STALE_MODEL\"},\"transcript_path\":\"$transcript\"}" \
  | XDG_CACHE_HOME="$c/cache" WEAVE_STATUSLINE_UPDATE=0 WEAVE_COMMANDS_UPDATE=0 HOME="$c/home" \
    WEAVE_ROUTER_BASE_URL='' ANTHROPIC_BASE_URL='' WEAVE_ROUTER_KEY='' ANTHROPIC_CUSTOM_HEADERS='' \
    bash "$c/proj/.claude/cc-statusline.sh" >/dev/null 2>&1
wait_for 5 test -f "$cache_file"
check "project install caches from its own key, not the user-scope one" \
  "$(cat "$cache_file" 2>/dev/null)" "1"
out="$(echo "{\"model\":{\"id\":\"$STALE_MODEL\"},\"transcript_path\":\"$transcript\"}" \
  | XDG_CACHE_HOME="$c/cache" WEAVE_STATUSLINE_UPDATE=0 WEAVE_COMMANDS_UPDATE=0 HOME="$c/home" \
    WEAVE_ROUTER_BASE_URL='' ANTHROPIC_BASE_URL='' WEAVE_ROUTER_KEY='' ANTHROPIC_CUSTOM_HEADERS='' \
    bash "$c/proj/.claude/cc-statusline.sh" 2>&1)"
check "project install hides via its own org setting" "$out" ""

# Visible org (hidden=false) caches "0" and keeps rendering normally.
c="$work/g3"; mkdir -p "$c/proj/.claude" "$c/cache"
printf '{"hide_terminal_surfaces": false}' > "$c/ds.json"
write_install "$c/proj" project "rk_proj_visible" "file://$c/ds.json"
cache_file="$(gate_cache "$c/cache" "$c/proj/.claude/cc-statusline.sh")"
echo "{\"model\":{\"id\":\"$STALE_MODEL\"},\"transcript_path\":\"$transcript\"}" \
  | XDG_CACHE_HOME="$c/cache" WEAVE_STATUSLINE_UPDATE=0 WEAVE_COMMANDS_UPDATE=0 HOME="$c/home" \
    WEAVE_ROUTER_BASE_URL='' ANTHROPIC_BASE_URL='' WEAVE_ROUTER_KEY='' ANTHROPIC_CUSTOM_HEADERS='' \
    bash "$c/proj/.claude/cc-statusline.sh" >/dev/null 2>&1
wait_for 5 test -f "$cache_file"
check "visible org caches the visible setting" "$(cat "$cache_file" 2>/dev/null)" "0"
out="$(echo "{\"model\":{\"id\":\"$STALE_MODEL\"},\"transcript_path\":\"$transcript\"}" \
  | XDG_CACHE_HOME="$c/cache" WEAVE_STATUSLINE_UPDATE=0 WEAVE_COMMANDS_UPDATE=0 HOME="$c/home" \
    WEAVE_ROUTER_BASE_URL='' ANTHROPIC_BASE_URL='' WEAVE_ROUTER_KEY='' ANTHROPIC_CUSTOM_HEADERS='' \
    bash "$c/proj/.claude/cc-statusline.sh" 2>&1 | sed 's/\x1b\[[0-9;]*m//g')"
check_contains "visible org still renders the statusline" "$out" "deepseek/deepseek-v4-pro"
check_not_contains "successful display-settings fetch does not show a routing warning" "$out" "routing unverified"

# An org that hides terminal surfaces takes effect within minutes, not hours:
# with the default TTL, a visible cache written 10 minutes ago is already stale,
# so the next render starts a refresh and the one after it goes blank.
c="$work/g3b"; mkdir -p "$c/proj/.claude" "$c/cache"
printf '{"hide_terminal_surfaces": true}' > "$c/ds.json"
write_install "$c/proj" project "rk_proj_newly_hidden" "file://$c/ds.json"
cache_file="$(gate_cache "$c/cache" "$c/proj/.claude/cc-statusline.sh")"
mkdir -p "$(dirname "$cache_file")"
printf '0' > "$cache_file"
touch -d '10 minutes ago' "$cache_file" 2>/dev/null || touch -t "$(date -d '10 minutes ago' +%Y%m%d%H%M 2>/dev/null || date -v-10M +%Y%m%d%H%M)" "$cache_file"
echo "{\"model\":{\"id\":\"$STALE_MODEL\"},\"transcript_path\":\"$transcript\"}" \
  | env -u WEAVE_DISPLAY_SETTINGS_TTL_SECONDS XDG_CACHE_HOME="$c/cache" WEAVE_STATUSLINE_UPDATE=0 WEAVE_COMMANDS_UPDATE=0 HOME="$c/home" \
    WEAVE_ROUTER_BASE_URL='' ANTHROPIC_BASE_URL='' WEAVE_ROUTER_KEY='' ANTHROPIC_CUSTOM_HEADERS='' \
    bash "$c/proj/.claude/cc-statusline.sh" >/dev/null 2>&1
wait_for 5 grep -qx 1 "$cache_file"
check "a 10-minute-old visible cache refreshes to the newly hidden setting" "$(cat "$cache_file" 2>/dev/null)" "1"
out="$(echo "{\"model\":{\"id\":\"$STALE_MODEL\"},\"transcript_path\":\"$transcript\"}" \
  | env -u WEAVE_DISPLAY_SETTINGS_TTL_SECONDS XDG_CACHE_HOME="$c/cache" WEAVE_STATUSLINE_UPDATE=0 WEAVE_COMMANDS_UPDATE=0 HOME="$c/home" \
    WEAVE_ROUTER_BASE_URL='' ANTHROPIC_BASE_URL='' WEAVE_ROUTER_KEY='' ANTHROPIC_CUSTOM_HEADERS='' \
    bash "$c/proj/.claude/cc-statusline.sh" 2>&1)"
check "a newly hidden org blanks the statusline within the default TTL" "$out" ""

# A disconnected linked plan is cached from display-settings and named with its reconnect command.
c="$work/g3plans"; mkdir -p "$c/proj/.claude" "$c/cache"
printf '{"hide_terminal_surfaces": false, "disconnected_plans": ["claude", "bad plan"]}' > "$c/ds.json"
write_install "$c/proj" project "rk_proj_plans" "file://$c/ds.json"
cache_file="$(gate_cache "$c/cache" "$c/proj/.claude/cc-statusline.sh")"
echo "{\"model\":{\"id\":\"$STALE_MODEL\"},\"transcript_path\":\"$transcript\"}" \
  | XDG_CACHE_HOME="$c/cache" WEAVE_STATUSLINE_UPDATE=0 WEAVE_COMMANDS_UPDATE=0 HOME="$c/home" \
    WEAVE_ROUTER_BASE_URL='' ANTHROPIC_BASE_URL='' WEAVE_ROUTER_KEY='' ANTHROPIC_CUSTOM_HEADERS='' \
    bash "$c/proj/.claude/cc-statusline.sh" >/dev/null 2>&1
wait_for 5 test -f "$cache_file.plans"
check "disconnected plans are cached without invalid names" "$(cat "$cache_file.plans" 2>/dev/null)" "claude"
out="$(echo "{\"model\":{\"id\":\"$STALE_MODEL\"},\"transcript_path\":\"$transcript\"}" \
  | XDG_CACHE_HOME="$c/cache" WEAVE_STATUSLINE_UPDATE=0 WEAVE_COMMANDS_UPDATE=0 HOME="$c/home" \
    WEAVE_ROUTER_BASE_URL='' ANTHROPIC_BASE_URL='' WEAVE_ROUTER_KEY='' ANTHROPIC_CUSTOM_HEADERS='' \
    bash "$c/proj/.claude/cc-statusline.sh" 2>&1 | sed 's/\x1b\[[0-9;]*m//g')"
check_contains "statusline names the disconnected plan and its reconnect command" "$out" "Claude plan needs login: npx @weave-os/router login claude --scope project --dir $c/proj"
check_not_contains "statusline omits plans that are not disconnected" "$out" "Codex plan needs login"
printf '{"hide_terminal_surfaces": false, "disconnected_plans": []}' > "$c/ds.json"
touch -d '2 hours ago' "$cache_file" 2>/dev/null || touch -t "$(date -d '2 hours ago' +%Y%m%d%H%M 2>/dev/null || date -v-2H +%Y%m%d%H%M)" "$cache_file"
echo "{\"model\":{\"id\":\"$STALE_MODEL\"},\"transcript_path\":\"$transcript\"}" \
  | XDG_CACHE_HOME="$c/cache" WEAVE_STATUSLINE_UPDATE=0 WEAVE_COMMANDS_UPDATE=0 HOME="$c/home" \
    WEAVE_ROUTER_BASE_URL='' ANTHROPIC_BASE_URL='' WEAVE_ROUTER_KEY='' ANTHROPIC_CUSTOM_HEADERS='' \
    bash "$c/proj/.claude/cc-statusline.sh" >/dev/null 2>&1
wait_for 5 test ! -s "$cache_file.plans"
check "a reconnected plan clears the cached warning" "$(cat "$cache_file.plans" 2>/dev/null)" ""

# A plans list older than the TTL is not shown: a statusline that has not
# refreshed in days (unreachable router, idle install) must not report a plan
# state the account may have left long ago.
c="$work/g3stale"; mkdir -p "$c/proj/.claude" "$c/cache"
write_install "$c/proj" project "rk_proj_stale" "file://$c/missing.json"
cache_file="$(gate_cache "$c/cache" "$c/proj/.claude/cc-statusline.sh")"
mkdir -p "$(dirname "$cache_file")"
printf '0' > "$cache_file"
printf 'claude' > "$cache_file.plans"
for f in "$cache_file" "$cache_file.plans"; do
  touch -d '2 days ago' "$f" 2>/dev/null || touch -t "$(date -d '2 days ago' +%Y%m%d%H%M 2>/dev/null || date -v-2d +%Y%m%d%H%M)" "$f"
done
out="$(echo "{\"model\":{\"id\":\"$STALE_MODEL\"},\"transcript_path\":\"$transcript\"}" \
  | XDG_CACHE_HOME="$c/cache" WEAVE_STATUSLINE_UPDATE=0 WEAVE_COMMANDS_UPDATE=0 HOME="$c/home" \
    WEAVE_ROUTER_BASE_URL='' ANTHROPIC_BASE_URL='' WEAVE_ROUTER_KEY='' ANTHROPIC_CUSTOM_HEADERS='' \
    bash "$c/proj/.claude/cc-statusline.sh" 2>&1 | sed 's/\x1b\[[0-9;]*m//g')"
check_contains "stale plans cache still renders the statusline" "$out" "deepseek/deepseek-v4-pro"
check_not_contains "a plans list older than the TTL is not shown" "$out" "Claude plan"

# A fresh hidden cache decides without any network access: the install points
# at an unreachable endpoint, but the pre-seeded fresh cache blanks the
# statusline on the very first run.
c="$work/g4"; mkdir -p "$c/proj/.claude" "$c/cache"
write_install "$c/proj" project "rk_key" "file://$c/missing.json"
cache_file="$(gate_cache "$c/cache" "$c/proj/.claude/cc-statusline.sh")"
mkdir -p "$(dirname "$cache_file")"
printf '1' > "$cache_file"
out="$(echo "{\"model\":{\"id\":\"$STALE_MODEL\"},\"transcript_path\":\"$transcript\"}" \
  | XDG_CACHE_HOME="$c/cache" WEAVE_STATUSLINE_UPDATE=0 WEAVE_COMMANDS_UPDATE=0 HOME="$c/home" \
    WEAVE_ROUTER_BASE_URL='' ANTHROPIC_BASE_URL='' WEAVE_ROUTER_KEY='' ANTHROPIC_CUSTOM_HEADERS='' \
    bash "$c/proj/.claude/cc-statusline.sh" 2>&1)"
check "fresh hidden cache blanks the statusline without touching the network" "$out" ""

# A hidden cache past its TTL stays hidden while it refreshes: an hourly expiry
# must not flash routing details to a blind experiment subject.
c="$work/g5grace"; mkdir -p "$c/proj/.claude" "$c/cache"
write_install "$c/proj" project "rk_key" "file://$c/missing.json"
cache_file="$(gate_cache "$c/cache" "$c/proj/.claude/cc-statusline.sh")"
mkdir -p "$(dirname "$cache_file")"
printf '1' > "$cache_file"
touch -d '2 hours ago' "$cache_file" 2>/dev/null || touch -t "$(date -d '2 hours ago' +%Y%m%d%H%M 2>/dev/null || date -v-2H +%Y%m%d%H%M)" "$cache_file"
out="$(echo "{\"model\":{\"id\":\"$STALE_MODEL\"},\"transcript_path\":\"$transcript\"}" \
  | XDG_CACHE_HOME="$c/cache" WEAVE_STATUSLINE_UPDATE=0 WEAVE_COMMANDS_UPDATE=0 HOME="$c/home" \
    WEAVE_ROUTER_BASE_URL='' ANTHROPIC_BASE_URL='' WEAVE_ROUTER_KEY='' ANTHROPIC_CUSTOM_HEADERS='' \
    bash "$c/proj/.claude/cc-statusline.sh" 2>&1)"
check "hidden cache past the TTL stays hidden within the grace period" "$out" ""

# A hidden cache past the grace period must fail open, not pin the gate closed:
# the endpoint is unreachable and the statusline renders normally instead of
# staying hidden forever.
c="$work/g5"; mkdir -p "$c/proj/.claude" "$c/cache"
write_install "$c/proj" project "rk_key" "file://$c/missing.json"
cache_file="$(gate_cache "$c/cache" "$c/proj/.claude/cc-statusline.sh")"
mkdir -p "$(dirname "$cache_file")"
printf '1' > "$cache_file"
touch -d '2 days ago' "$cache_file" 2>/dev/null || touch -t "$(date -d '2 days ago' +%Y%m%d%H%M 2>/dev/null || date -v-2d +%Y%m%d%H%M)" "$cache_file"
out="$(echo "{\"model\":{\"id\":\"$STALE_MODEL\"},\"transcript_path\":\"$transcript\"}" \
  | XDG_CACHE_HOME="$c/cache" WEAVE_STATUSLINE_UPDATE=0 WEAVE_COMMANDS_UPDATE=0 HOME="$c/home" \
    WEAVE_ROUTER_BASE_URL='' ANTHROPIC_BASE_URL='' WEAVE_ROUTER_KEY='' ANTHROPIC_CUSTOM_HEADERS='' \
    WEAVE_DISPLAY_SETTINGS_HIDDEN_GRACE_SECONDS=86400 \
    bash "$c/proj/.claude/cc-statusline.sh" 2>&1 | sed 's/\x1b\[[0-9;]*m//g')"
check_contains "hidden cache past the grace period fails open when the router is unreachable" "$out" "deepseek/deepseek-v4-pro"
sleep 1
check "failed refresh leaves the stale cache untouched" "$(cat "$cache_file" 2>/dev/null)" "1"

# Cache miss with an unreachable router renders normally (fail-open on first
# run) and the failed refresh leaves no cache file behind.
c="$work/g6"; mkdir -p "$c/proj/.claude" "$c/cache"
write_install "$c/proj" project "rk_key" "file://$c/missing.json"
cache_file="$(gate_cache "$c/cache" "$c/proj/.claude/cc-statusline.sh")"
out="$(echo "{\"model\":{\"id\":\"$STALE_MODEL\"},\"transcript_path\":\"$transcript\"}" \
  | XDG_CACHE_HOME="$c/cache" WEAVE_STATUSLINE_UPDATE=0 WEAVE_COMMANDS_UPDATE=0 HOME="$c/home" \
    WEAVE_ROUTER_BASE_URL='' ANTHROPIC_BASE_URL='' WEAVE_ROUTER_KEY='' ANTHROPIC_CUSTOM_HEADERS='' \
    bash "$c/proj/.claude/cc-statusline.sh" 2>&1 | sed 's/\x1b\[[0-9;]*m//g')"
check_contains "cache miss with an unreachable router renders normally" "$out" "deepseek/deepseek-v4-pro"
sleep 1
check "failed refresh writes no cache file" "$(test -f "$cache_file" && echo present || echo absent)" "absent"

# Hold the first fetch until the second refresh has exited. Model mkdir's
# false-success race (uutils 0.10.0): both callers can report success creating
# the same directory. The lock must still exclude the second fetch.
c="$work/g7"; mkdir -p "$c/proj/.claude" "$c/cache" "$c/bin"
write_install "$c/proj" project "rk_key" "file://$c/ds.json"
printf '{"hide_terminal_surfaces": true}' > "$c/ds.json"
cache_file="$(gate_cache "$c/cache" "$c/proj/.claude/cc-statusline.sh")"
real_mkdir="$(command -v mkdir)"
cat > "$c/bin/mkdir" <<'SHIM'
#!/usr/bin/env bash
if [ "$#" -eq 1 ] && [ "$1" = "$WEAVE_TEST_LOCK" ]; then
  "$WEAVE_TEST_REAL_MKDIR" "$@" 2>/dev/null || [ -d "$1" ] || exit 1
  : > "$WEAVE_TEST_ATTEMPT"
else
  exec "$WEAVE_TEST_REAL_MKDIR" "$@"
fi
SHIM
cat > "$c/bin/curl" <<'SHIM'
#!/usr/bin/env bash
echo fetch >> "$WEAVE_TEST_CALLS"
if (set -C; : > "$WEAVE_TEST_INFLIGHT") 2>/dev/null; then
  deadline=$(($(date +%s) + 15))
  until [ -f "$WEAVE_TEST_RELEASE" ]; do
    [ "$(date +%s)" -lt "$deadline" ] || exit 1
    sleep 0.01
  done
  rm -f "$WEAVE_TEST_INFLIGHT"
  printf '{"hide_terminal_surfaces": true}'
else
  echo overlap >> "$WEAVE_TEST_OVERLAP"
  printf '{"hide_terminal_surfaces": false}'
fi
SHIM
chmod +x "$c/bin/mkdir" "$c/bin/curl"
: > "$c/calls"; : > "$c/overlap"
concurrent_gate_refresh() {
  echo "{\"model\":{\"id\":\"$STALE_MODEL\"},\"transcript_path\":\"$transcript\"}" \
    | PATH="$c/bin:$PATH" XDG_CACHE_HOME="$c/cache" WEAVE_STATUSLINE_UPDATE=0 \
      WEAVE_COMMANDS_UPDATE=0 HOME="$c/home" WEAVE_ROUTER_BASE_URL='' ANTHROPIC_BASE_URL='' \
      WEAVE_ROUTER_KEY='' ANTHROPIC_CUSTOM_HEADERS='' WEAVE_TEST_LOCK="$cache_file.lock" \
      WEAVE_TEST_REAL_MKDIR="$real_mkdir" WEAVE_TEST_ATTEMPT="$c/$1-attempt" \
      WEAVE_TEST_CALLS="$c/calls" WEAVE_TEST_RELEASE="$c/release" \
      WEAVE_TEST_INFLIGHT="$c/inflight" WEAVE_TEST_OVERLAP="$c/overlap" \
      bash "$c/proj/.claude/cc-statusline.sh" 3>&1 >/dev/null 2>&1
}
# FD 3 keeps each pipe open in detached descendants; cat exits only once the
# entire refresh has finished, not merely its foreground statusline process.
concurrent_gate_refresh first | cat >/dev/null &
first_refresh=$!
if wait_for 15 test -f "$c/inflight"; then
  ok "first refresh is held in the fetch"
else
  no "first refresh is held in the fetch" "fetch started" "no fetch after 15s"
fi
concurrent_gate_refresh second | cat >/dev/null &
wait "$!"
check "second refresh attempted the held lock" \
  "$(test -f "$c/second-attempt" && echo yes)" yes
check "concurrent refreshes never fetch at the same time" \
  "$(wc -l < "$c/overlap" | tr -d ' ')" 0
check "only the lock owner fetches while held" "$(wc -l < "$c/calls" | tr -d ' ')" 1
: > "$c/release"
wait "$first_refresh"
check "a stale cache does trigger a background refresh" "$(cat "$cache_file" 2>/dev/null)" 1
check "the refresh owner releases the lock" "$(test -d "$cache_file.lock" && echo held)" ""

# An ABANDONED lock (crashed holder) must not block refreshes forever: a
# pre-seeded lock older than the reclaim threshold gets taken over, the fetch
# happens, and the lock is released rather than leaked.
c="$work/g8"; mkdir -p "$c/proj/.claude" "$c/cache" "$c/bin"
write_install "$c/proj" project "rk_key" "file://$c/ds.json"
printf '{"hide_terminal_surfaces": true}' > "$c/ds.json"
cache_file="$(gate_cache "$c/cache" "$c/proj/.claude/cc-statusline.sh")"
mkdir -p "$(dirname "$cache_file")"
mkdir -p "$cache_file.lock"
touch -t 202001010000 "$cache_file.lock"
echo "{\"model\":{\"id\":\"$STALE_MODEL\"},\"transcript_path\":\"$transcript\"}" \
  | XDG_CACHE_HOME="$c/cache" WEAVE_STATUSLINE_UPDATE=0 WEAVE_COMMANDS_UPDATE=0 HOME="$c/home" \
    WEAVE_ROUTER_BASE_URL='' ANTHROPIC_BASE_URL='' WEAVE_ROUTER_KEY='' ANTHROPIC_CUSTOM_HEADERS='' \
    bash "$c/proj/.claude/cc-statusline.sh" >/dev/null 2>&1
wait_for 15 test -f "$cache_file"
check "an abandoned lock is reclaimed rather than blocking refreshes forever" \
  "$(cat "$cache_file" 2>/dev/null)" "1"
# The cache is written just before the lock is released, so sampling right
# after the write catches the holder mid-release. Poll for the release.
if wait_for 15 not_a_dir "$cache_file.lock"; then
  ok "a reclaimed lock is released, not leaked"
else
  no "a reclaimed lock is released, not leaked" "lock removed" "still held after 15s"
fi

# A lock a live holder still owns must be left alone: a fresh lock means a
# refresh is already in flight, so this invocation must not fetch behind it.
c="$work/g9"; mkdir -p "$c/proj/.claude" "$c/cache"
write_install "$c/proj" project "rk_key" "file://$c/ds.json"
printf '{"hide_terminal_surfaces": true}' > "$c/ds.json"
cache_file="$(gate_cache "$c/cache" "$c/proj/.claude/cc-statusline.sh")"
mkdir -p "$(dirname "$cache_file")"
mkdir -p "$cache_file.lock"
echo "{\"model\":{\"id\":\"$STALE_MODEL\"},\"transcript_path\":\"$transcript\"}" \
  | XDG_CACHE_HOME="$c/cache" WEAVE_STATUSLINE_UPDATE=0 WEAVE_COMMANDS_UPDATE=0 HOME="$c/home" \
    WEAVE_ROUTER_BASE_URL='' ANTHROPIC_BASE_URL='' WEAVE_ROUTER_KEY='' ANTHROPIC_CUSTOM_HEADERS='' \
    bash "$c/proj/.claude/cc-statusline.sh" >/dev/null 2>&1
sleep 2
check "a lock a live holder owns is left alone" \
  "$(test -f "$cache_file" && echo wrote || echo skipped)" "skipped"

# /router-status is answered by the prompt hook without a model turn.
h="$work/prompt-hook"; mkdir -p "$h/cache"; make_installed "$h/cc.sh"
jq -cn '{type:"assistant",message:{id:"msg_1",model:"claude-haiku-4-5",usage:{input_tokens:1000,output_tokens:200}}}' > "$h/transcript.jsonl"
jq -cn --arg t "$h/transcript.jsonl" '{session_id:"sess-1",model:{id:"claude-opus-4-7"},transcript_path:$t}' \
  | XDG_CACHE_HOME="$h/cache" WEAVE_STATUSLINE_UPDATE=0 bash "$h/cc.sh" >/dev/null 2>&1
cached="$(cat "$h/cache/weave-router/claude-status/sess-1.line" 2>/dev/null || true)"
check_contains "statusline caches its session line for /router-status" "$cached" "you picked opus-4-7 → served haiku-4-5"
jq -cn --arg t "$h/transcript.jsonl" '{session_id:"sess-auto",model:{id:"weave-auto[1m]"},transcript_path:$t}' \
  | XDG_CACHE_HOME="$h/cache" WEAVE_STATUSLINE_UPDATE=0 bash "$h/cc.sh" >/dev/null 2>&1
cached="$(cat "$h/cache/weave-router/claude-status/sess-auto.line" 2>/dev/null || true)"
check_contains "Weave Auto shows only the served model" "$cached" "served haiku-4-5"
check_not_contains "Weave Auto is not labeled as a picked model" "$cached" "you picked"
jq -cn '{session_id:"sess-fresh",model:{id:"claude-opus-4-7"},transcript_path:"/nonexistent"}' \
  | XDG_CACHE_HOME="$h/cache" WEAVE_STATUSLINE_UPDATE=0 bash "$h/cc.sh" >/dev/null 2>&1
if [ ! -e "$h/cache/weave-router/claude-status/sess-fresh.line" ]; then ok "a session with no response yet caches nothing"; else no "a session with no response yet caches nothing" "no cache file" "$(cat "$h/cache/weave-router/claude-status/sess-fresh.line")"; fi
hook_out() { # hook_out <prompt> [env...]
  local prompt="$1"; shift
  jq -cn --arg p "$prompt" '{session_id:"sess-1",hook_event_name:"UserPromptSubmit",prompt:$p}' \
    | env -u ANTHROPIC_BASE_URL -u ANTHROPIC_CUSTOM_HEADERS XDG_CACHE_HOME="$h/cache" WEAVE_STATUSLINE_UPDATE=0 "$@" bash "$h/cc.sh" --prompt-hook 2>&1
}
out="$(hook_out '/router-status' ANTHROPIC_BASE_URL=https://router.example ANTHROPIC_CUSTOM_HEADERS=$'X-Weave-Router-Key: rk_x\nX-App: claude-code')"
check_contains "/router-status stops the prompt before a model turn" "$(jq -r '.continue' <<<"$out")" "false"
reason="$(jq -r '.stopReason' <<<"$out")"
check_contains "/router-status reports routing on" "$reason" "Weave Router is on: Claude Code sends requests to https://router.example."
check_contains "/router-status shows this session's line" "$reason" "This session: you picked opus-4-7 → served haiku-4-5"
printf '%s' '{"own_seats":[{"provider":"claude","primary_used_percent":42.6,"primary_window_minutes":300,"secondary_used_percent":18,"secondary_window_minutes":10080,"observed_at":"2026-11-18T12:00:00Z"},{"provider":"codex","primary_used_percent":7,"primary_window_minutes":120,"secondary_used_percent":0,"secondary_window_minutes":0,"observed_at":"2026-11-18T12:00:00Z"}]}' >"$h/seats.json"
out="$(hook_out '/router-status' ANTHROPIC_BASE_URL="file://$h/seats.json" ANTHROPIC_CUSTOM_HEADERS=$'X-Weave-Router-Key: rk_x\nX-Weave-User-Email: dev@example.com')"
check_contains "/router-status shows the caller's own seat usage" "$(jq -r '.stopReason' <<<"$out")" "Your Claude seat: 5h 42% · week 18% (as of 12:00 UTC)"
check_contains "/router-status labels each window by its reported duration" "$(jq -r '.stopReason' <<<"$out")" "Your Codex seat: 2h 7% (as of 12:00 UTC)"
check_not_contains "/router-status never echoes the router key" "$reason" "rk_x"
out="$(hook_out ' /router-status ')"
check_contains "/router-status reports routing off without the router env" "$(jq -r '.stopReason' <<<"$out")" "Weave Router is off"
out="$(printf '{"prompt":"/router-status"}' | XDG_CACHE_HOME="$h/cache" ANTHROPIC_BASE_URL=https://api.anthropic.com bash "$h/cc.sh" --prompt-hook --dir '/tmp/my proj')"
check_contains "a --dir install suggests commands for that install" "$(jq -r '.stopReason' <<<"$out")" "status --claude --dir /tmp/my\\ proj"
out="$(hook_out '/router-status' ANTHROPIC_BASE_URL=https://api.anthropic.com)"
check_contains "project-scope off (base URL back at Anthropic) reports off" "$(jq -r '.stopReason' <<<"$out")" "Weave Router is off"
out="$(hook_out '/router-status' ANTHROPIC_BASE_URL=https://other.example)"
check_contains "a base URL without a router key is called out" "$(jq -r '.stopReason' <<<"$out")" "no Weave Router key is set"
out="$(hook_out 'please explain /router-status')"
if [ -z "$out" ]; then ok "other prompts pass through the hook untouched"; else no "other prompts pass through the hook untouched" "no output" "$out"; fi
out="$(jq -cn '{session_id:"../x",prompt:"/router-status"}' | env -u ANTHROPIC_BASE_URL XDG_CACHE_HOME="$h/cache" bash "$h/cc.sh" --prompt-hook 2>&1)"
check_contains "an unsafe session id falls back to no session line" "$(jq -r '.stopReason' <<<"$out")" "No routed turn yet in this session."

# /router-help is answered locally with zero LLM inference.
out="$(hook_out '/router-help')"
check_contains "/router-help stops the prompt before a model turn" "$(jq -r '.continue' <<<"$out")" "false"
reason="$(jq -r '.stopReason' <<<"$out")"
check_contains "/router-help lists active commands" "$reason" "/force-model"
check_contains "/router-help links subscriptions settings" "$reason" "https://app.weaveos.com/home/router/settings/subscriptions"
check_not_contains "/router-help does not mention retired router-models" "$reason" "router-models"
out="$(hook_out '/router-help please')"
if [ -z "$out" ]; then ok "/router-help with trailing text passes through"; else no "/router-help with trailing text passes through" "no output" "$out"; fi

# /router-session is answered locally when session_id is present (and passes through to proxy otherwise).
out="$(hook_out '/router-session')"
check_contains "/router-session stops the prompt before a model turn" "$(jq -r '.continue' <<<"$out")" "false"
check_contains "/router-session includes session id and dashboard link" "$(jq -r '.stopReason' <<<"$out")" "https://app.weaveos.com/home/router/sessions/sess-1"
out="$(printf '{"prompt":"/router-session"}' | XDG_CACHE_HOME="$h/cache" WEAVE_STATUSLINE_UPDATE=0 bash "$h/cc.sh" --prompt-hook 2>&1)"
if [ -z "$out" ]; then ok "/router-session without session_id passes through to proxy"; else no "/router-session without session_id passes through to proxy" "no output" "$out"; fi

# /router-on and /router-off run locally via npx with zero LLM inference.
mkdir -p "$h/toggle-bin"
cat >"$h/toggle-bin/npx" <<'NPX'
#!/usr/bin/env bash
printf '%s\n' "$*" >"$WEAVE_TEST_NPX_LOG"
printf '\033[32mWeave Router toggled ok\033[0m\n'
exit "${WEAVE_TEST_NPX_RC:-0}"
NPX
chmod +x "$h/toggle-bin/npx"
out="$(jq -cn '{session_id:"sess-1",prompt:"/router-off"}' \
  | HOME="$h" PATH="$h/toggle-bin:$PATH" WEAVE_TEST_NPX_LOG="$h/npx.log" XDG_CACHE_HOME="$h/cache" WEAVE_STATUSLINE_UPDATE=0 bash "$h/cc.sh" --prompt-hook --scope project 2>&1)"
check_contains "/router-off stops the prompt before a model turn" "$(jq -r '.continue' <<<"$out")" "false"
reason="$(jq -r '.stopReason' <<<"$out")"
check_contains "/router-off surfaces toggle output with ANSI stripped" "$reason" "Weave Router toggled ok"
check_contains "/router-off reminds the user to restart Claude Code" "$reason" "next Claude Code launch"
check_contains "/router-off preserves --scope project in npx call" "$(cat "$h/npx.log")" "off --claude --scope project"
out="$(jq -cn '{session_id:"sess-1",prompt:"/router-on"}' \
  | HOME="$h" PATH="$h/toggle-bin:$PATH" WEAVE_TEST_NPX_LOG="$h/npx.log" XDG_CACHE_HOME="$h/cache" WEAVE_STATUSLINE_UPDATE=0 bash "$h/cc.sh" --prompt-hook 2>&1)"
check_contains "/router-on stops the prompt before a model turn" "$(jq -r '.continue' <<<"$out")" "false"
check_contains "/router-on runs on --claude" "$(cat "$h/npx.log")" "on --claude"
out="$(jq -cn '{session_id:"sess-1",prompt:"/router-off"}' \
  | HOME="$h" PATH="$h/toggle-bin:$PATH" WEAVE_TEST_NPX_LOG="$h/npx.log" WEAVE_TEST_NPX_RC=1 XDG_CACHE_HOME="$h/cache" WEAVE_STATUSLINE_UPDATE=0 bash "$h/cc.sh" --prompt-hook 2>&1)"
check_contains "/router-off failure still stops the turn" "$(jq -r '.continue' <<<"$out")" "false"
check_not_contains "/router-off failure omits restart note" "$(jq -r '.stopReason' <<<"$out")" "next Claude Code launch"

# install.sh ships the statusline as a heredoc; genprices keeps only the price
# block in sync, so a code edit to one copy silently diverges from the other.
installer="$script_dir/../install.sh"
if [ -f "$installer" ]; then
  start="$(grep -n 'STATUSLINE_EOF' "$installer" | head -1 | cut -d: -f1)"
  end="$(grep -n 'STATUSLINE_EOF' "$installer" | tail -1 | cut -d: -f1)"
  if [ -n "$start" ] && [ -n "$end" ] && [ "$end" -gt "$start" ]; then
    awk -v s="$start" -v e="$end" 'NR>s && NR<e' "$installer" > "$work/heredoc.sh"
    if diff -q "$work/heredoc.sh" "$statusline" >/dev/null 2>&1; then
      ok "install.sh heredoc matches cc-statusline.sh"
    else
      no "install.sh heredoc matches cc-statusline.sh" "byte-identical copies" \
        "$(diff "$work/heredoc.sh" "$statusline" | head -5)"
    fi
  else
    no "install.sh heredoc matches cc-statusline.sh" "locatable STATUSLINE_EOF markers" "not found"
  fi
fi

# The display-settings refresh carries the caller's identity headers so the
# router can hide surfaces for that user (e.g. a blind experiment subject).
c="$work/gid"; mkdir -p "$c/proj/.claude" "$c/cache" "$c/bin"
cp "$upstream" "$c/proj/.claude/cc-statusline.sh"
cat > "$c/proj/.claude/settings.json" <<EOF
{"env":{"ANTHROPIC_BASE_URL":"http://router.invalid","ANTHROPIC_CUSTOM_HEADERS":"X-Weave-Router-Key: rk_key\nX-Weave-User-Email: subject@example.com\nX-Weave-User-Name: \"bad\nX-Other: ignored"}}
EOF
cat > "$c/bin/curl" <<'SHIM'
#!/usr/bin/env bash
while [ "$#" -gt 0 ]; do
  [ "$1" = "-K" ] && cat "$2" > "$WEAVE_TEST_HEADERS"
  shift
done
printf '{"hide_terminal_surfaces": true}'
SHIM
chmod +x "$c/bin/curl"
echo "{\"model\":{\"id\":\"$STALE_MODEL\"},\"transcript_path\":\"$transcript\"}" \
  | PATH="$c/bin:$PATH" WEAVE_TEST_HEADERS="$c/headers" XDG_CACHE_HOME="$c/cache" WEAVE_STATUSLINE_UPDATE=0 WEAVE_COMMANDS_UPDATE=0 HOME="$c/home" \
    WEAVE_ROUTER_BASE_URL='' ANTHROPIC_BASE_URL='' WEAVE_ROUTER_KEY='' ANTHROPIC_CUSTOM_HEADERS='' \
    bash "$c/proj/.claude/cc-statusline.sh" >/dev/null 2>&1
wait_for 5 test -s "$c/headers"
headers="$(cat "$c/headers" 2>/dev/null)"
check_contains "display-settings refresh forwards the user email" "$headers" 'header = "X-Weave-User-Email: subject@example.com"'
check_not_contains "display-settings refresh drops unsafe identity values" "$headers" "bad"
check_not_contains "display-settings refresh drops unrelated headers" "$headers" "X-Other"

# A blind experiment subject's picker drops Weave Auto and resets a Weave Auto
# pick to the default; both come back when the experiment ends. A named model
# the user picks in between stays.
run_weave_auto_refresh() { # run_weave_auto_refresh <case_dir>
  rm -f "$(gate_cache "$1/cache" "$1/proj/.claude/cc-statusline.sh")"
  echo "{\"model\":{\"id\":\"$STALE_MODEL\"},\"transcript_path\":\"$transcript\"}" \
    | XDG_CACHE_HOME="$1/cache" WEAVE_STATUSLINE_UPDATE=0 WEAVE_COMMANDS_UPDATE=0 HOME="$1/home" \
      WEAVE_ROUTER_BASE_URL='' ANTHROPIC_BASE_URL='' WEAVE_ROUTER_KEY='' ANTHROPIC_CUSTOM_HEADERS='' \
      bash "$1/proj/.claude/cc-statusline.sh" >/dev/null 2>&1
  wait_for 5 test -f "$(gate_cache "$1/cache" "$1/proj/.claude/cc-statusline.sh")"
  wait_for 5 test ! -d "$(gate_cache "$1/cache" "$1/proj/.claude/cc-statusline.sh").lock"
}
weave_auto_option='{"model":"weave-auto[1m]","label":"Weave Auto","description":"Weave picks the best model for each turn","behavesAs":"claude-opus-5-5"}'
c="$work/gauto"; mkdir -p "$c/proj/.claude" "$c/cache"
write_install "$c/proj" project "rk_proj_auto" "file://$c/ds.json"
jq --argjson option "$weave_auto_option" '.model = "weave-auto[1m]" | .modelPicker.options = [$option, {"model":"my-model","label":"Mine"}]' \
  "$c/proj/.claude/settings.json" >"$c/settings.tmp" && mv "$c/settings.tmp" "$c/proj/.claude/settings.json"
printf '{"hide_terminal_surfaces": true, "hide_weave_auto": true}' > "$c/ds.json"
run_weave_auto_refresh "$c"
check "experiment subject's picker drops Weave Auto" \
  "$(jq -c '[.modelPicker.options[].model]' "$c/proj/.claude/settings.json")" '["my-model"]'
check "experiment subject on Weave Auto falls back to the default model" \
  "$(jq -r '.model // "unset"' "$c/proj/.claude/settings.json")" "unset"
check "hiding Weave Auto keeps the router settings" \
  "$(jq -r '.env.ANTHROPIC_BASE_URL' "$c/proj/.claude/settings.json")" "file://$c/ds.json"
run_weave_auto_refresh "$c"
check "a repeated hidden refresh leaves the picker alone" \
  "$(jq -c '[.modelPicker.options[].model]' "$c/proj/.claude/settings.json")" '["my-model"]'
printf '{"hide_terminal_surfaces": false, "hide_weave_auto": false}' > "$c/ds.json"
run_weave_auto_refresh "$c"
check "ended experiment restores the Weave Auto row" \
  "$(jq -c '.modelPicker.options[0]' "$c/proj/.claude/settings.json")" "$(jq -c . <<<"$weave_auto_option")"
check "ended experiment restores the Weave Auto pick" \
  "$(jq -r '.model // "unset"' "$c/proj/.claude/settings.json")" "weave-auto[1m]"
printf '{"hide_terminal_surfaces": true, "hide_weave_auto": true}' > "$c/ds.json"
run_weave_auto_refresh "$c"
jq '.model = "claude-sonnet-5-5"' "$c/proj/.claude/settings.json" >"$c/settings.tmp" && mv "$c/settings.tmp" "$c/proj/.claude/settings.json"
printf '{"hide_terminal_surfaces": false, "hide_weave_auto": false}' > "$c/ds.json"
run_weave_auto_refresh "$c"
check "a model picked during the experiment survives its end" \
  "$(jq -r '.model' "$c/proj/.claude/settings.json")" "claude-sonnet-5-5"
check "the Weave Auto row still comes back" \
  "$(jq -c '[.modelPicker.options[].model]' "$c/proj/.claude/settings.json")" '["weave-auto[1m]","my-model"]'
# Claude Code saves a /model pick to the user settings, so a project-scope
# subject who picks a model during the experiment keeps it after the end.
c2="$work/gauto-user-pick"; mkdir -p "$c2/proj/.claude" "$c2/cache" "$c2/home/.claude"
write_install "$c2/proj" project "rk_proj_auto" "file://$c2/ds.json"
jq --argjson option "$weave_auto_option" '.model = "weave-auto[1m]" | .modelPicker.options = [$option]' \
  "$c2/proj/.claude/settings.json" >"$c2/settings.tmp" && mv "$c2/settings.tmp" "$c2/proj/.claude/settings.json"
printf '{"hide_weave_auto": true}' > "$c2/ds.json"
run_weave_auto_refresh "$c2"
printf '{"model":"haiku"}\n' >"$c2/home/.claude/settings.json"
printf '{"hide_weave_auto": false}' > "$c2/ds.json"
run_weave_auto_refresh "$c2"
check "a user-scope pick during the experiment keeps the project pick unset" \
  "$(jq -r '.model // "unset"' "$c2/proj/.claude/settings.json")" "unset"
check "a user-scope pick still brings the Weave Auto row back" \
  "$(jq -c '[.modelPicker.options[].model]' "$c2/proj/.claude/settings.json")" '["weave-auto[1m]"]'

# A user-scope Weave Auto pick that is itself hidden when the project restores
# is not a new choice, so the project pick comes back.
c3="$work/gauto-user-auto"; mkdir -p "$c3/proj/.claude" "$c3/cache" "$c3/home/.claude"
write_install "$c3/proj" project "rk_proj_auto" "file://$c3/ds.json"
jq --argjson option "$weave_auto_option" '.model = "weave-auto[1m]" | .modelPicker.options = [$option]' \
  "$c3/proj/.claude/settings.json" >"$c3/settings.tmp" && mv "$c3/settings.tmp" "$c3/proj/.claude/settings.json"
printf '{"model":"weave-auto[1m]"}\n' >"$c3/home/.claude/settings.json"
printf '{"hide_weave_auto": true}' > "$c3/ds.json"
run_weave_auto_refresh "$c3"
printf '{}\n' >"$c3/home/.claude/settings.json"
printf '{"hide_weave_auto": false}' > "$c3/ds.json"
run_weave_auto_refresh "$c3"
check "a hidden user-scope Weave Auto pick does not block the project restore" \
  "$(jq -r '.model // "unset"' "$c3/proj/.claude/settings.json")" "weave-auto[1m]"

# A router without the field never touches the picker.
printf '{"hide_terminal_surfaces": true}' > "$c/ds.json"
run_weave_auto_refresh "$c"
check "a response without hide_weave_auto keeps Weave Auto" \
  "$(jq -c '[.modelPicker.options[].model]' "$c/proj/.claude/settings.json")" '["weave-auto[1m]","my-model"]'

# ---------- incremental transcript scan ----------
#
# Each render keeps a per-transcript scan state and reads only the bytes
# appended since the previous render. Results must match a cold full scan.
scan_render() { # scan_render <cache_home> <transcript> [model_id]
  echo "{\"model\":{\"id\":\"${3:-claude-opus-4-7}\"},\"transcript_path\":\"$2\"}" \
    | XDG_CACHE_HOME="$1" HOME="$1/home" WEAVE_STATUSLINE_UPDATE=0 WEAVE_COMMANDS_UPDATE=0 \
      WEAVE_STATUSLINE_CONTEXT=0 WEAVE_ROUTER_BASE_URL='' ANTHROPIC_BASE_URL='' \
      WEAVE_ROUTER_KEY='' ANTHROPIC_CUSTOM_HEADERS='' bash "$upstream" 2>&1 \
    | sed 's/\x1b\[[0-9;]*m//g'
}
scan_turn() { # scan_turn <id> <model> <input_tokens> [filler_bytes]
  jq -cn --arg id "$1" --arg model "$2" --argjson in "$3" --arg pad "$(head -c "${4:-600}" /dev/zero | tr '\0' x)" \
    '{type:"assistant",message:{id:$id,model:$model,content:[{type:"text",text:$pad}],usage:{input_tokens:$in,output_tokens:500,cache_creation_input_tokens:100,cache_read_input_tokens:20000}}}'
}
transcript_slug() { # mirrors the state-file name in cc-statusline.sh
  local slug="${1//[!A-Za-z0-9._-]/_}" checksum=0 i code
  for (( i = 0; i < ${#1}; i++ )); do
    printf -v code '%d' "'${1:i:1}"
    checksum=$(( (checksum * 31 + code) % 4294967291 ))
  done
  printf '%s-%s' "${slug:$(( ${#slug} > 150 ? ${#slug} - 150 : 0 ))}" "$checksum"
}

c="$work/scan"; mkdir -p "$c"
t="$c/session.jsonl"
{
  head -n 1 "$c/../routing-evidence/pin.jsonl"
  scan_turn msg_a claude-sonnet-4-5 1000
  scan_turn msg_a claude-sonnet-4-5 1000
  scan_turn msg_b claude-haiku-4-5 4000
} > "$t"
scan_render "$c/warm" "$t" >/dev/null
check "a render stores the transcript scan state" \
  "$(test -f "$c/warm/weave-router/transcripts/$(transcript_slug "$t").scan" && echo yes)" "yes"
{
  scan_turn msg_b claude-haiku-4-5 4000
  jq -cn '{type:"assistant",message:{model:"weave-router",router_command:{version:1,id:"11111111-2222-4333-8444-555555555555",command:"force_model",disposition:"accepted",pin:{transition:"applied",model:"synthetic-model",provider:"synthetic"}},content:[]}}'
  scan_turn msg_c claude-sonnet-4-5 9000
  printf 'not-json\n'
} >> "$t"
warm="$(scan_render "$c/warm" "$t")"
cold="$(scan_render "$c/cold-1" "$t")"
check "an appended transcript renders the same as a cold scan" "$warm" "$cold"
check_contains "an appended pin acknowledgment is folded in" "$warm" "last pin: synthetic-model"
check_contains "an appended response model is the latest" "$warm" "served sonnet-4-5"

sed -i.bak 's/not-json/{"type":"assistant","message":{"id":"msg_d","model":"gpt-5.4","usage":{"input_tokens":7}}}/' "$t"
warm="$(scan_render "$c/warm" "$t")"
cold="$(scan_render "$c/cold-2" "$t")"
check "a rewritten transcript renders the same as a cold scan" "$warm" "$cold"
check_contains "a rewritten transcript drops the replaced line" "$warm" "served gpt-5.4"

printf '%s' "$(scan_turn msg_e claude-haiku-4-5 10)" >> "$t"
warm="$(scan_render "$c/warm" "$t")"
check_contains "an unterminated final record still counts" "$warm" "served haiku-4-5"
printf '\n' >> "$t"
check "a completed final record renders the same as a cold scan" \
  "$(scan_render "$c/warm" "$t")" "$(scan_render "$c/cold-3" "$t")"

: > "$t"
scan_turn msg_f claude-opus-4-7 100 >> "$t"
check "a truncated transcript renders the same as a cold scan" \
  "$(scan_render "$c/warm" "$t")" "$(scan_render "$c/cold-4" "$t")"

# A large session costs a full scan once; later renders read only the tail.
big="$c/big.jsonl"
for i in $(seq 1 400); do scan_turn "msg_big_$i" claude-sonnet-4-5 "$i" 4000; done > "$c/chunk.jsonl"
for _ in $(seq 1 25); do cat "$c/chunk.jsonl"; done > "$big"
mkdir -p "$c/tail-log"
cat > "$c/tail-log/tail" <<SHIM
#!/usr/bin/env bash
[ "\$1" != -c ] || printf '%s\n' "\$2" >> "$c/tail-args"
exec "$(command -v tail)" "\$@"
SHIM
chmod +x "$c/tail-log/tail"
PATH="$c/tail-log:$PATH" scan_render "$c/big-warm" "$big" >/dev/null
scan_turn msg_big_tail claude-haiku-4-5 7 >> "$big"
: > "$c/tail-args"
warm="$(PATH="$c/tail-log:$PATH" scan_render "$c/big-warm" "$big")"
check "a render after an append reads only the new bytes" \
  "$(awk -v size="$(wc -c < "$big")" '{ start = substr($0, 2) + 0 } END { print (start > 1 && size - start < 20000) ? "tail" : "full" }' "$c/tail-args")" "tail"
check "a large appended transcript renders the same as a cold scan" "$warm" "$(scan_render "$c/big-cold" "$big")"

# One render per transcript at a time: an overlapping render reuses the last
# line instead of starting a second scan that would be cancelled anyway.
lock="$c/warm/weave-router/transcripts/$(transcript_slug "$t").lock"
scan_render "$c/warm" "$t" >/dev/null
scan_turn msg_g claude-sonnet-4-5 100 >> "$t"
sleep 30 & holder=$!
mkdir -p "$lock"; echo "$holder" > "$lock/owner"
check_contains "an overlapping render repeats the last line" "$(scan_render "$c/warm" "$t")" "served opus-4-7"
kill "$holder" 2>/dev/null; wait "$holder" 2>/dev/null
check_contains "a dead render's lock is reclaimed" "$(scan_render "$c/warm" "$t")" "served sonnet-4-5"
check "a finished render releases its lock" "$(test -d "$lock" && echo held || echo free)" "free"
touch "${lock%.lock}.head.99999" "${lock%.lock}.scan.next.99999" "${lock%.lock}.line.99999"
scan_render "$c/warm" "$t" >/dev/null
check "a render clears per-render files that cancelled renders left behind" \
  "$(find "${lock%/*}" -name "$(transcript_slug "$t").*.[0-9]*" | wc -l | tr -d ' ')" "0"
scan_turn msg_j claude-haiku-4-5 100 >> "$t"
mkdir -p "$lock"
check_contains "a young lock without an owner is still being taken" "$(scan_render "$c/warm" "$t")" "served sonnet-4-5"
check "a young lock without an owner is not reclaimed" "$(test -d "$lock" && echo held || echo free)" "held"
rmdir "$lock"

# Without a writable cache the transcript is still scanned, just not saved.
: > "$c/not-a-dir"
check_contains "a cache that cannot be created still scans the transcript" \
  "$(scan_render "$c/not-a-dir" "$t")" "served haiku-4-5"
if [ "$(id -u)" != 0 ]; then
  read_only="$c/read-only"; scan_render "$read_only" "$t" >/dev/null
  chmod 500 "$read_only/weave-router/transcripts"
  check_contains "a cache that cannot be written still scans the transcript" \
    "$(scan_render "$read_only" "$t")" "served haiku-4-5"
  chmod 700 "$read_only/weave-router/transcripts"
fi

# A jq.exe that ends lines with CRLF must not break resuming the transcript fold.
# The transcript prefix must not reach any process's arguments.
mkdir -p "$c/crlf"
cat > "$c/crlf/jq" <<SHIM
#!/usr/bin/env bash
printf '%s\n' "\$*" >> "$c/jq-args"
case "\$*" in
  *"--rawfile saved"*) "$(command -v jq)" "\$@" | sed 's/\$/\r/' ;;
  *) exec "$(command -v jq)" "\$@" ;;
esac
SHIM
chmod +x "$c/crlf/jq"
crlf_t="$c/crlf.jsonl"
{ printf '{"type":"user","message":{"content":"private-prompt-marker"}}\n'; scan_turn msg_h claude-sonnet-4-5 10; } > "$crlf_t"
PATH="$c/crlf:$PATH" scan_render "$c/crlf-cache" "$crlf_t" >/dev/null
scan_turn msg_i claude-haiku-4-5 10 >> "$crlf_t"
out="$(PATH="$c/crlf:$PATH" scan_render "$c/crlf-cache" "$crlf_t")"
check_contains "a CRLF jq still renders the latest model" "$out" "served haiku-4-5"
check "a CRLF jq saves a resumable offset" \
  "$(sed -n 4p "$c/crlf-cache/weave-router/transcripts/$(transcript_slug "$crlf_t").scan")" "$(wc -c < "$crlf_t" | tr -d ' ')"
check "the transcript prefix is not passed as an argument" \
  "$(grep -c private-prompt-marker "$c/jq-args")" "0"
check "saved scan state holds no transcript text" \
  "$(grep -c private-prompt-marker "$c/crlf-cache/weave-router/transcripts/$(transcript_slug "$crlf_t").scan")" "0"

# Paths that differ only in characters the slug replaces keep separate state.
mkdir -p "$c/a/b" "$c/a_b"
scan_turn msg_j claude-opus-4-7 10 > "$c/a/b/s.jsonl"
scan_turn msg_k claude-haiku-4-5 10 > "$c/a_b/s.jsonl"
scan_render "$c/slug-cache" "$c/a/b/s.jsonl" >/dev/null
slug_lock="$c/slug-cache/weave-router/transcripts/$(transcript_slug "$c/a/b/s.jsonl").lock"
sleep 30 & holder=$!
mkdir -p "$slug_lock"; echo "$holder" > "$slug_lock/owner"
check_contains "a transcript whose slug matches another's renders its own model" \
  "$(scan_render "$c/slug-cache" "$c/a_b/s.jsonl")" "served haiku-4-5"
kill "$holder" 2>/dev/null; wait "$holder" 2>/dev/null

# An unreachable display-settings endpoint is retried after a pause, not on
# every render.
c="$work/ds-fail"; mkdir -p "$c/proj/.claude" "$c/cache" "$c/bin"
write_install "$c/proj" project "rk_key" "file://$c/missing.json"
cache_file="$(gate_cache "$c/cache" "$c/proj/.claude/cc-statusline.sh")"
cat > "$c/bin/curl" <<'SHIM'
#!/usr/bin/env bash
echo fetch >> "$WEAVE_TEST_CALLS"
exit 7
SHIM
chmod +x "$c/bin/curl"
: > "$c/calls"
failing_gate_render() {
  echo "{\"model\":{\"id\":\"$STALE_MODEL\"},\"transcript_path\":\"$transcript\"}" \
    | PATH="$c/bin:$PATH" XDG_CACHE_HOME="$c/cache" WEAVE_STATUSLINE_UPDATE=0 \
      WEAVE_COMMANDS_UPDATE=0 HOME="$c/home" WEAVE_ROUTER_BASE_URL='' ANTHROPIC_BASE_URL='' \
      WEAVE_ROUTER_KEY='' ANTHROPIC_CUSTOM_HEADERS='' WEAVE_DISPLAY_SETTINGS_COLD_WAIT_TENTHS=0 \
      WEAVE_TEST_CALLS="$c/calls" bash "$c/proj/.claude/cc-statusline.sh" >/dev/null 2>&1
}
failing_gate_render
wait_for 5 test -f "$cache_file.failed"
check "a failed display-settings refresh is recorded" "$(test -f "$cache_file.failed" && echo yes)" "yes"
failing_gate_render; failing_gate_render
sleep 1
check "a recent failure suppresses further refreshes" "$(wc -l < "$c/calls" | tr -d ' ')" "1"
touch -d '@1' "$cache_file.failed" 2>/dev/null || touch -t 197001010000 "$cache_file.failed"
failing_gate_render
wait_for 5 line_count_at_least "$c/calls" 2
check "an old failure is retried" "$(wc -l < "$c/calls" | tr -d ' ')" "2"

echo
echo "$pass passed, $fail failed"
[ "$fail" -eq 0 ]
