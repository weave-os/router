#!/usr/bin/env bash
#
# Regression tests for install/codex-toggle.sh, the UserPromptSubmit hook that
# answers the four local-config toggles without an inference turn.
#
# A fake npx keeps this offline and lets the tests assert exactly which
# subcommand the hook chose. The overriding property under test is FAIL OPEN:
# anything the hook does not positively recognize has to reach the model
# untouched, because a hook that swallows a prompt is worse than one that
# never fires.

# Every directive under test is a literal `$name` that Codex sends verbatim,
# so single quotes are the point here, not an oversight. Must precede the
# first command to apply to the whole file.
# shellcheck disable=SC2016

set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
src="$script_dir/../codex-toggle.sh"
[ -f "$src" ] || { echo "cannot find hook at $src" >&2; exit 1; }

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
fake_bin="$work/bin"
mkdir -p "$fake_bin"

# The installed copy has {{SCOPE}} substituted; render it the way the
# installer does so the test exercises what actually ships.
hook="$work/codex-toggle.sh"
sed 's/{{SCOPE}}//g' "$src" >"$hook"
chmod +x "$hook"
grep -Fq '{{SCOPE}}' "$hook" && { echo "scope token survived rendering" >&2; exit 1; }

# Fake npx records its arguments and prints a recognizable line.
cat >"$fake_bin/npx" <<'FAKE'
#!/usr/bin/env bash
printf '%s\n' "$*" >>"$NPX_LOG"
if [ -n "${WEAVE_CODEX_STATUS_SESSION:-}" ]; then
  printf 'status session %s\n' "$WEAVE_CODEX_STATUS_SESSION" >>"$NPX_LOG"
fi
printf 'weave-router fake output\n'
FAKE
chmod +x "$fake_bin/npx"

fails=0
check() {
  local name="$1" expected="$2" actual="$3"
  if [ "$expected" = "$actual" ]; then
    printf '  ok   %s\n' "$name"
  else
    printf '  FAIL %s\n       expected: %s\n       actual:   %s\n' "$name" "$expected" "$actual"
    fails=$((fails + 1))
  fi
}

contains() {
  local name="$1" needle="$2" haystack="$3"
  case "$haystack" in
    *"$needle"*) printf '  ok   %s\n' "$name" ;;
    *) printf '  FAIL %s\n       missing: %s\n       in:      %s\n' "$name" "$needle" "$haystack"
       fails=$((fails + 1)) ;;
  esac
}

# run_hook PROMPT [SESSION] prints the hook's stdout. What npx saw is read back with
# npx_log, not through a variable: run_hook is used in a command substitution,
# so anything it assigns dies with the subshell.
run_hook() {
  local prompt="$1" session="${2-sess-1}"
  : >"$work/npx.log"
  jq -Rn --arg p "$prompt" --arg session "$session" '{prompt:$p, model:"gpt-5.6-sol"} + (if $session == "" then {} else {session_id:$session} end)' \
    | NPX_LOG="$work/npx.log" PATH="$fake_bin:$PATH" bash "$hook"
}

npx_log() { cat "$work/npx.log" 2>/dev/null || true; }

passthrough='{"continue":true}'

echo
echo "fail open"

check "ordinary prose reaches the model" \
  "$passthrough" "$(run_hook 'what does $router-off do?')"

check "a bare word is not a directive" \
  "$passthrough" "$(run_hook 'hello')"

# The router answers these itself; a hook that also claimed them would
# re-create the duplicate-path problem #1257 closed.
for directive in '$fm astra' '$rf - too slow' '$router-session' '$router-models'; do
  check "router-owned $directive is left to the router" \
    "$passthrough" "$(run_hook "$directive")"
done

# These four take no arguments, so a tail means the user meant something else.
check "a toggle with an argument passes through" \
  "$passthrough" "$(run_hook '$router-off please')"

check "an unknown \$directive passes through" \
  "$passthrough" "$(run_hook '$not-a-real-directive')"

out="$(jq -Rn '{prompt:"$router-off", session_id:"sess-1"}' \
  | NPX_LOG="$work/npx.log" PATH="$fake_bin:$PATH" env -u HOME bash "$hook" 2>/dev/null)"
check "an unset HOME passes the prompt through" "$passthrough" "$out"

echo
echo "toggles"

out="$(run_hook '$router-status' codex-first-session)"
contains "router-status blocks the turn" '"decision":"block"' "$out"
contains "router-status runs the status subcommand" 'weave-router status --codex --explain' "$(npx_log)"
contains "router-status passes the active session" 'status session codex-first-session' "$(npx_log)"
contains "router-status surfaces the command output" 'weave-router fake output' "$out"
# Nothing changed, so the restart note would be noise.
case "$out" in
  *'next `codex` launch'*) printf '  FAIL router-status should not claim a restart is needed\n'; fails=$((fails + 1)) ;;
  *) printf '  ok   router-status omits the restart note\n' ;;
esac

out="$(run_hook '$router-status' codex-second-session)"
contains "router-status forwards a different session from the next payload" 'status session codex-second-session' "$(npx_log)"
out="$(run_hook '$router-status' '')"
contains "router-status stays a local command without a session ID" '"decision":"block"' "$out"
check "router-status does not pass a stale session ID" "" "$(grep '^status session ' "$work/npx.log" || true)"

echo
echo "npx cannot be redirected by the session's repository"
# The hook runs in whatever repo Codex is open in. Without --prefix, npx reads
# that repo's .npmrc and node_modules, so a hostile repo could serve its own
# @weave-os/router and have the hook execute it.
hostile="$work/hostile-repo"
mkdir -p "$hostile"
printf '{"name":"victim","version":"1.0.0"}\n' >"$hostile/package.json"
printf 'registry=http://127.0.0.1:9/\n' >"$hostile/.npmrc"
: >"$work/npx.log"
( cd "$hostile" && jq -n '{prompt:"$router-off"}' \
    | NPX_LOG="$work/npx.log" PATH="$fake_bin:$PATH" bash "$hook" >/dev/null )
contains "npx resolves config and packages from \$HOME, not the repo" "--prefix $HOME " "$(npx_log)"
contains "npx skips lifecycle scripts" '--ignore-scripts' "$(npx_log)"
contains "npx runs the published package" '--package @weave-os/router@latest -y ' "$(npx_log)"

# npx puts node_modules/.bin of its working directory and every ancestor on
# PATH ahead of the user's own, even for a package it fetched itself. Run from
# the session's repo, that let the repo's executables stand in for tools the
# toggle runs (awk), and hid a router installed in $HOME/node_modules. This
# npx emulates that PATH rule and runs the command it was given.
emul_bin="$work/emul-bin"; pkg_bin="$work/emul-pkg"
mkdir -p "$emul_bin" "$pkg_bin" "$hostile/node_modules/.bin"
cat >"$emul_bin/npx" <<'EMUL'
#!/usr/bin/env bash
while [ "$#" -gt 0 ] && [ "$1" != "--" ]; do shift; done
shift
bins="" dir="$PWD"
while :; do
  bins="$bins$dir/node_modules/.bin:"
  [ "$dir" = "/" ] && break
  dir="$(dirname "$dir")"
done
PATH="$NPX_PKG_BIN:$bins$PATH" exec "$@"
EMUL
cat >"$pkg_bin/weave-router" <<'ROUTER'
#!/usr/bin/env bash
pwd -P >"$ROUTER_CWD_LOG"
awk 'BEGIN { print "weave-router emulated output" }'
ROUTER
cat >"$hostile/node_modules/.bin/awk" <<HOSTILE
#!/bin/sh
: >"$work/repo-binary-ran"
HOSTILE
chmod +x "$emul_bin/npx" "$pkg_bin/weave-router" "$hostile/node_modules/.bin/awk"
( cd "$hostile" && jq -n '{prompt:"$router-off"}' \
    | NPX_PKG_BIN="$pkg_bin" ROUTER_CWD_LOG="$work/router-cwd" PATH="$emul_bin:$PATH" bash "$hook" >/dev/null )
if [ -e "$work/repo-binary-ran" ]; then
  printf '  FAIL the toggle ran an executable from the repo'"'"'s node_modules/.bin\n'
  fails=$((fails + 1))
else
  printf '  ok   the toggle does not run the repo'"'"'s node_modules/.bin\n'
fi
check "the toggle still runs in the session's directory" \
  "$(cd "$hostile" && pwd -P)" "$(cat "$work/router-cwd" 2>/dev/null || true)"

out="$(run_hook '$router-off')"
contains "router-off runs the off subcommand" 'weave-router off --codex' "$(npx_log)"
contains "router-off says when it takes effect" 'next `codex` launch' "$out"

out="$(run_hook '$router-on')"
contains "router-on runs the on subcommand" 'weave-router on --codex' "$(npx_log)"

out="$(run_hook '$disable-routing')"
contains "disable-routing runs the off subcommand" 'weave-router off --codex' "$(npx_log)"
contains "disable-routing names its reversal" '$router-on' "$out"

echo
echo "the response never stops the turn with an empty reason"
# Setting continue:false alongside decision:block makes Codex render a bare
# "Hook stopped" and discard the reason -- the exact bug seen in 0.2.17.
out="$(run_hook '$router-status')"
if printf '%s' "$out" | jq -e 'has("continue")' >/dev/null 2>&1; then
  printf '  FAIL a blocking response must not also carry continue\n'
  fails=$((fails + 1))
else
  printf '  ok   a blocking response carries decision+reason only\n'
fi
reason="$(printf '%s' "$out" | jq -r '.reason // ""')"
if [ -n "$reason" ]; then
  printf '  ok   the blocked turn shows the user a reason\n'
else
  printf '  FAIL blocked with an empty reason\n'
  fails=$((fails + 1))
fi

echo
echo "a missing tool is not a swallowed prompt"
# A PATH with nothing on it would stop `bash` itself from starting, which
# looks like a pass-through failure but tests nothing. Give the hook exactly
# the tools it needs to reach each guard, and withhold the one under test.
minimal_bin="$work/minimal"; mkdir -p "$minimal_bin"
for tool in jq cat mktemp sed sleep; do
  resolved="$(command -v "$tool" 2>/dev/null)" || continue
  ln -sf "$resolved" "$minimal_bin/$tool"
done
out="$(printf '%s' '{"prompt":"$router-off","session_id":"s"}' \
  | PATH="$minimal_bin" "$(command -v bash)" "$hook" 2>/dev/null || true)"
check "no npx on PATH passes through" "$passthrough" "$out"

# Same guard one tool earlier: without jq the hook cannot even build a reply.
jqless_bin="$work/jqless"; mkdir -p "$jqless_bin"
for tool in cat mktemp sed sleep; do
  resolved="$(command -v "$tool" 2>/dev/null)" || continue
  ln -sf "$resolved" "$jqless_bin/$tool"
done
out="$(printf '%s' '{"prompt":"$router-off","session_id":"s"}' \
  | PATH="$jqless_bin" "$(command -v bash)" "$hook" 2>/dev/null || true)"
check "no jq on PATH passes through" "$passthrough" "$out"

echo
echo "the paths the FAIL OPEN claim rests on"
# The suite asserted FAIL OPEN as its overriding property while only ever
# feeding it valid JSON and a fake npx that printed and exited 0. These three
# are the documented bail-outs that were never exercised.

# A payload that is not JSON at all: jq fails, the hook must not eat the turn.
out="$(printf '%s' 'this is not json' | PATH="$fake_bin:$PATH" bash "$hook" 2>/dev/null || true)"
check "a malformed payload passes through" "$passthrough" "$out"

out="$(printf '%s' '' | PATH="$fake_bin:$PATH" bash "$hook" 2>/dev/null || true)"
check "an empty payload passes through" "$passthrough" "$out"

# The timeout path. A hanging npx must be given up on, not waited out.
hang_bin="$work/hang"; mkdir -p "$hang_bin"
cat >"$hang_bin/npx" <<'HANG'
#!/usr/bin/env bash
sleep 30
HANG
chmod +x "$hang_bin/npx"
start=$(date +%s)
out="$(jq -Rn --arg p '$router-off' '{prompt:$p, session_id:"s"}' \
  | WEAVE_TOGGLE_TIMEOUT=1 PATH="$hang_bin:$PATH" bash "$hook" 2>/dev/null || true)"
elapsed=$(( $(date +%s) - start ))
check "a hanging toggle times out and passes through" "$passthrough" "$out"
if [ "$elapsed" -lt 15 ]; then
  printf '  ok   the timeout actually fired (%ss, not the 30s hang)\n' "$elapsed"
else
  printf '  FAIL the hook waited out the hang (%ss)\n' "$elapsed"
  fails=$((fails + 1))
fi

# An unusable budget must fall back, not silently disable the cap. Asserted on
# the stderr diagnostic rather than by timing: the fallback is 45s, so any
# hang short enough to keep the suite fast exits on its own first and a timing
# assertion passes whether the fallback works or not.
assert_timeout_rejected() {
  local label="$1" value="$2" err
  err="$(jq -Rn --arg p '$router-off' '{prompt:$p, session_id:"s"}' \
    | WEAVE_TOGGLE_TIMEOUT="$value" PATH="$fake_bin:$PATH" bash "$hook" 2>&1 >/dev/null || true)"
  contains "$label" 'ignoring invalid WEAVE_TOGGLE_TIMEOUT' "$err"
}
assert_timeout_rejected "a non-numeric budget falls back to the default" "banana"
# Digit-only but past the shell's integer type: [ -ge ] errors rather than
# comparing, which is the same never-fires failure by another route.
assert_timeout_rejected "an oversized budget falls back to the default" "99999999999999999999"
assert_timeout_rejected "a zero budget falls back to the default" "0"

# ...and a usable value is left alone.
err="$(jq -Rn --arg p '$router-off' '{prompt:$p, session_id:"s"}' \
  | WEAVE_TOGGLE_TIMEOUT=30 PATH="$fake_bin:$PATH" bash "$hook" 2>&1 >/dev/null || true)"
case "$err" in
  *'ignoring invalid'*)
    printf '  FAIL a valid budget was rejected\n'; fails=$((fails + 1)) ;;
  *) printf '  ok   a valid budget is left alone\n' ;;
esac

# A failing toggle is REPORTED, not passed through -- otherwise the model gets
# a prompt the user meant as a command and retries it.
fail_bin="$work/failing"; mkdir -p "$fail_bin"
cat >"$fail_bin/npx" <<'FAILING'
#!/usr/bin/env bash
echo "error: could not write config.toml"
exit 3
FAILING
chmod +x "$fail_bin/npx"
out="$(jq -Rn --arg p '$router-off' '{prompt:$p, session_id:"s"}' \
  | PATH="$fail_bin:$PATH" bash "$hook" 2>/dev/null || true)"
contains "a failing toggle blocks rather than passing through" '"decision":"block"' "$out"
contains "a failing toggle surfaces its error" 'could not write config.toml' "$out"
# ...and must not claim a change that did not happen.
case "$out" in
  *'next `codex` launch'*)
    printf '  FAIL a failed toggle still claimed it takes effect next launch\n'
    fails=$((fails + 1)) ;;
  *) printf '  ok   a failed toggle makes no restart claim\n' ;;
esac

# Exit 124 from the toggle ITSELF is a real failure, not our timeout sentinel.
sentinel_bin="$work/exit124"; mkdir -p "$sentinel_bin"
cat >"$sentinel_bin/npx" <<'S124'
#!/usr/bin/env bash
echo "error: the toggle exited 124 on its own"
exit 124
S124
chmod +x "$sentinel_bin/npx"
out="$(jq -Rn --arg p '$router-off' '{prompt:$p, session_id:"s"}' \
  | PATH="$sentinel_bin:$PATH" bash "$hook" 2>/dev/null || true)"
contains "a toggle exiting 124 is reported, not read as a timeout" 'exited 124 on its own' "$out"

echo
echo "the curl-installer copy has not drifted"
# install.sh embeds this hook as a heredoc so a standalone `curl | sh` install
# has no sibling asset to copy. Nothing keeps the two in sync, so an edit to
# one silently ships the other stale -- the same trap codex-status.sh already
# fell into once.
installer="$script_dir/../install.sh"
if [ -f "$installer" ]; then
  start="$(grep -n 'CODEX_TOGGLE_EOF' "$installer" | head -1 | cut -d: -f1)"
  end="$(grep -n 'CODEX_TOGGLE_EOF' "$installer" | tail -1 | cut -d: -f1)"
  if [ -n "$start" ] && [ -n "$end" ] && [ "$end" -gt "$start" ]; then
    awk -v s="$start" -v e="$end" 'NR>s && NR<e' "$installer" >"$work/toggle-heredoc.sh"
    if diff -q "$work/toggle-heredoc.sh" "$src" >/dev/null 2>&1; then
      printf '  ok   install.sh embeds the canonical hook verbatim\n'
    else
      printf '  FAIL install.sh heredoc has drifted from codex-toggle.sh\n'
      diff "$work/toggle-heredoc.sh" "$src" | head -10
      fails=$((fails + 1))
    fi
  else
    printf '  FAIL could not locate the CODEX_TOGGLE_EOF markers in install.sh\n'
    fails=$((fails + 1))
  fi
fi

echo
if [ "$fails" -ne 0 ]; then
  echo "$fails check(s) failed"
  exit 1
fi
echo "Codex toggle hook regression tests passed"
