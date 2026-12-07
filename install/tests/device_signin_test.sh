#!/usr/bin/env bash
#
# Regression tests for the installer's "Sign in to Weave" device-code flow.
#
# Fully offline: a fake curl plays the Weave app's device-login endpoints and
# refuses everything else, and `script` gives the installer a terminal so the
# interactive prompts run. Run directly or via `make test-install`.

set -uo pipefail
unset WEAVE_ROUTER_KEY WEAVE_USER_EMAIL WEAVE_ROUTER_URL WEAVE_APP_URL XDG_CONFIG_HOME COPILOT_HOME

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
installer="${INSTALLER:-$script_dir/../install.sh}"
[ -f "$installer" ] || { echo "cannot find installer at $installer" >&2; exit 1; }

if ! script --version 2>/dev/null | grep -q util-linux; then
  echo "skipping device sign-in tests: needs util-linux script for a terminal"
  exit 0
fi

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

fake_bin="$work/bin"
mkdir -p "$fake_bin" "$work/tmp"
cat >"$fake_bin/curl" <<'CURL'
#!/usr/bin/env bash
url=""
reads_stdin="false"
argv_secret="false"
for arg in "$@"; do
  case "$arg" in
    http://*|https://*) url="$arg" ;;
    @-) reads_stdin="true" ;;
    *wdevice_*|*rk_*) argv_secret="true" ;;
  esac
done
case "$url" in
  */api/install/device-logins*)
    [ "$argv_secret" = "false" ] || { echo "$url" >>"$FAKE_STATE_DIR/argv_leaks"; exit 2; } ;;
esac
body=""
[ "$reads_stdin" = "true" ] && body="$(cat)"
state="$FAKE_STATE_DIR"
if [ -n "${FAKE_REVOKED_KEY:-}" ] && [[ "$url" == */validate ]] && [[ "$body" == *"$FAKE_REVOKED_KEY"* ]]; then
  printf '401'
  exit 22
fi
if [ -n "${FAKE_FORBIDDEN_KEY:-}" ] && [[ "$url" == */validate ]] && [[ "$body" == *"$FAKE_FORBIDDEN_KEY"* ]]; then
  printf '403'
  exit 22
fi
case "$url" in
  */api/install/device-logins)
    printf '%s\n' "$body" >"$state/start_body"
    [ "${FAKE_START_STATUS:-200}" = "200" ] || { printf '{}\n%s' "$FAKE_START_STATUS"; exit 0; }
    printf '{"device_code":"wdevice_abc123","user_code":"BCDF-GHJK","verification_uri":"%s","verification_uri_complete":"https://approve.test/start/device?code=BCDF-GHJK","expires_in":"%s","interval":"%s"}\n200' \
      "${FAKE_VERIFY_URI:-https://approve.test/start/device}" "${FAKE_EXPIRES_IN:-30}" "${FAKE_INTERVAL:-1}"
    ;;
  */api/install/device-logins/token)
    printf '%s\n' "$body" >>"$state/poll_bodies"
    polls=$(( $(cat "$state/polls" 2>/dev/null || echo 0) + 1 ))
    echo "$polls" >"$state/polls"
    if [ "$polls" -lt 2 ]; then
      printf '{"error":"authorization_pending"}\n400'
    elif [ "${FAKE_GRANT:-approve}" = "deny" ]; then
      printf '{"error":"access_denied"}\n400'
    else
      printf '{"router_key":"%s"}\n200' "${FAKE_ROUTER_KEY:-rk_signed_in_device}"
    fi
    ;;
  */health) exit 0 ;;
  */validate) printf '200' ;;
  *) exit 22 ;;
esac
CURL
chmod +x "$fake_bin/curl"
# shellcheck disable=SC2016 # Preserve the stub's literal $1 for its execution.
printf '%s\n' '#!/usr/bin/env bash' 'printf "%s\n" "$1" >>"$FAKE_STATE_DIR/opened"' >"$fake_bin/xdg-open"
chmod +x "$fake_bin/xdg-open"
test_path="$fake_bin:$PATH"
# Git Bash's jq.exe ends each output line with CRLF.
crlf_bin="$work/crlf-bin"
mkdir -p "$crlf_bin"
cat >"$crlf_bin/jq" <<JQ
#!/usr/bin/env bash
case "\$*" in
  *.device_code*|*.user_code*|*.verification_uri*|*.interval*|*.expires_in*|*.router_key*|*.error*)
    $(command -v jq) "\$@" | sed 's/\$/\r/' ;;
  *) exec $(command -v jq) "\$@" ;;
esac
JQ
chmod +x "$crlf_bin/jq"
pty_base_url="http://127.0.0.1:9"

pass=0
fail=0
check() { # check <name> has|lacks|eq <haystack> <needle>
  local name="$1" mode="$2" haystack="$3" needle="$4" hit="false"
  case "$haystack" in *"$needle"*) hit="true" ;; esac
  if { [ "$mode" = "has" ] && [ "$hit" = "true" ]; } || { [ "$mode" = "lacks" ] && [ "$hit" = "false" ]; } \
     || { [ "$mode" = "eq" ] && [ "$haystack" = "$needle" ]; }; then
    echo "  ok   $name"; pass=$((pass + 1))
  else
    echo "  FAIL $name"; echo "         $mode: $needle"; echo "         in:  $haystack"; fail=$((fail + 1))
  fi
}

# pty_install <home> <answers> [VAR=value...] -- <installer args...> runs the
# installer on a terminal against the fake Weave app, typing <answers>.
pty_install() {
  local home="$1" answers="$2"; shift 2
  local extra_env=()
  while [ "${1:-}" != "--" ]; do extra_env+=("$1"); shift; done
  shift
  mkdir -p "$home/state"
  printf '%b' "$answers" | env HOME="$home" XDG_CACHE_HOME="$home/.cache" TMPDIR="$work/tmp" PATH="$test_path" NO_COLOR=1 \
    FAKE_STATE_DIR="$home/state" WEAVE_APP_URL="https://app.test" "${extra_env[@]}" \
    script -qe -c "bash $(printf '%q' "$installer") $* --scope user --email dev@example.com --base-url $pty_base_url" /dev/null 2>&1 \
    | tr -d '\r'
}

installed_key() {
  jq -r '.env.ANTHROPIC_CUSTOM_HEADERS // ""' "$1" 2>/dev/null | sed -n 's/^X-Weave-Router-Key: //p'
}

echo "install.sh device sign-in"

home="$work/approve"
out="$(pty_install "$home" '\n' -- --claude)"
check "offers sign-in before the paste prompt" has "$out" "Sign in to Weave in your browser"
check "shows the one-time code" has "$out" "BCDF-GHJK"
check "prints the approval link" has "$out" "https://approve.test/start/device?code=BCDF-GHJK"
check "opens the approval page without the code in the opener's argv" eq "$(cat "$home/state/opened" 2>/dev/null)" "https://approve.test/start/device"
check "saves the key issued for this machine" eq "$(installed_key "$home/.claude/settings.json")" "rk_signed_in_device"
check "never prints the issued key" lacks "$out" "rk_signed_in_device"
check "never prints the device code" lacks "$out" "wdevice_abc123"
check "ends by pointing at the combined dashboard" has "$out" "Usage from all your machines shows at https://app.test/home/router"
check "keeps polling while approval is pending" eq "$(cat "$home/state/polls" 2>/dev/null)" "2"
check "sends the machine id, hostname and OS" eq \
  "$(jq -r '[(.machine_id | length > 0), (.hostname | length > 0), (.os | length > 0)] | all' "$home/state/start_body" 2>/dev/null)" "true"
check "keeps the machine id private" eq "$(stat -c %a "$home/.weave/machine-id" 2>/dev/null || stat -f %Lp "$home/.weave/machine-id")" "600"
check "reuses the saved machine id" eq "$(jq -r .machine_id "$home/state/start_body")" "$(cat "$home/.weave/machine-id")"
check "keeps codes and keys out of curl's argv" eq "$(cat "$home/state/argv_leaks" 2>/dev/null || echo none)" "none"
check "polls with the device code" eq "$(head -n 1 "$home/state/poll_bodies")" '{"device_code":"wdevice_abc123"}'

home="$work/deny"
out="$(pty_install "$home" '\nrk_pasted_after_deny\n' FAKE_GRANT=deny -- --claude)"
check "a denied sign-in says so" has "$out" "denied in the browser"
check "a denied sign-in falls back to pasting a key" eq "$(installed_key "$home/.claude/settings.json")" "rk_pasted_after_deny"

home="$work/decline"
out="$(pty_install "$home" 'n\nrk_pasted\n' -- --claude)"
check "answering n goes straight to the paste prompt" eq "$(installed_key "$home/.claude/settings.json")" "rk_pasted"
check "answering n does not contact the app" eq "$(cat "$home/state/polls" 2>/dev/null || echo none)" "none"
check "a pasted key does not claim a linked device" lacks "$out" "Usage from all your machines"

home="$work/unavailable"
out="$(pty_install "$home" '\nrk_pasted_unavailable\n' FAKE_START_STATUS=404 -- --claude)"
check "an app without device sign-in falls back to pasting" eq "$(installed_key "$home/.claude/settings.json")" "rk_pasted_unavailable"

home="$work/env"
out="$(pty_install "$home" '' WEAVE_ROUTER_KEY=rk_from_env -- --claude)"
check "WEAVE_ROUTER_KEY skips sign-in" lacks "$out" "Sign in to Weave"
check "WEAVE_ROUTER_KEY is still installed" eq "$(installed_key "$home/.claude/settings.json")" "rk_from_env"

home="$work/rerun"
pty_install "$home" '\n' -- --claude >/dev/null
rm -f "$home/state/polls"
out="$(pty_install "$home" '' -- --claude)"
check "a configured machine keeps its key without signing in again" lacks "$out" "Sign in to Weave"
check "a configured machine does not contact the app" eq "$(cat "$home/state/polls" 2>/dev/null || echo none)" "none"

home="$work/second-client"
pty_install "$home" '\n' -- --claude >/dev/null
rm -f "$home/state/polls"
out="$(pty_install "$home" '' -- --codex)"
check "a second client on a signed-in machine does not sign in again" lacks "$out" "Sign in to Weave"
check "a second client on a signed-in machine does not contact the app" eq "$(cat "$home/state/polls" 2>/dev/null || echo none)" "none"
check "a second client reuses the machine's signed-in key" has "$(cat "$home/.codex/config.toml" 2>/dev/null)" "rk_signed_in_device"
check "keeps the signed-in key private" eq "$(stat -c %a "$home/.weave/router-keys" 2>/dev/null || stat -f %Lp "$home/.weave/router-keys")" "600"

home="$work/update-uninstalled"
pty_install "$home" '\n' -- --claude >/dev/null
out="$(pty_install "$home" '' -- update --codex)"
check "update does not configure a client that was never installed" has "$out" "No router key found for codex"
check "update leaves the uninstalled client's config alone" lacks "$(cat "$home/.codex/config.toml" 2>/dev/null)" "rk_signed_in_device"

home="$work/setup-handoff"
pty_install "$home" '\n' -- --claude >/dev/null
out="$(pty_install "$home" '' WEAVE_SETUP_SHARED_KEY=rk_from_setup -- --codex)"
check "the key setup just verified wins over the signed-in key" has "$(cat "$home/.codex/config.toml" 2>/dev/null)" "rk_from_setup"

home="$work/project-scope"
pty_install "$home" '\n' -- --claude >/dev/null
mkdir -p "$home/repo" && git -C "$home/repo" init -q
rm -f "$home/state/polls"
out="$(cd "$home/repo" && printf 'rk_pasted_project\n' | env HOME="$home" XDG_CACHE_HOME="$home/.cache" TMPDIR="$work/tmp" PATH="$test_path" NO_COLOR=1 \
  FAKE_STATE_DIR="$home/state" WEAVE_APP_URL="https://app.test" \
  script -qe -c "bash $(printf '%q' "$installer") --codex --scope project --email dev@example.com --base-url http://127.0.0.1:9" /dev/null 2>&1 | tr -d '\r')"
check "a project install does not copy the signed-in key into the checkout" lacks "$(cat "$home/repo/.codex/config.toml" 2>/dev/null)" "rk_signed_in_device"
check "a project install takes a pasted key" has "$(cat "$home/repo/.codex/config.toml" 2>/dev/null)" "rk_pasted_project"
check "a project install does not sign in again and revoke the machine's key" eq "$(cat "$home/state/polls" 2>/dev/null || echo none)" "none"
check "a project install keeps the machine's other clients on their key" eq "$(installed_key "$home/.claude/settings.json")" "rk_signed_in_device"

home="$work/non-interactive"
pty_install "$home" '\n' -- --claude >/dev/null
out="$(env HOME="$home" XDG_CACHE_HOME="$home/.cache" TMPDIR="$work/tmp" PATH="$test_path" NO_COLOR=1 \
  FAKE_STATE_DIR="$home/state" WEAVE_APP_URL="https://app.test" \
  bash "$installer" --codex --scope user --non-interactive --email dev@example.com --base-url http://127.0.0.1:9 </dev/null 2>&1)"
check "--non-interactive still needs an explicit key" has "$out" "--non-interactive set but WEAVE_ROUTER_KEY is empty"
check "--non-interactive does not install the signed-in key" lacks "$(cat "$home/.codex/config.toml" 2>/dev/null)" "rk_signed_in_device"

home="$work/headless"
pty_install "$home" '\n' -- --claude >/dev/null
out="$(env HOME="$home" XDG_CACHE_HOME="$home/.cache" TMPDIR="$work/tmp" PATH="$test_path" NO_COLOR=1 \
  FAKE_STATE_DIR="$home/state" WEAVE_APP_URL="https://app.test" \
  setsid bash "$installer" --codex --scope user --email dev@example.com --base-url http://127.0.0.1:9 </dev/null 2>&1)"
check "a run with no terminal does not install the signed-in key" lacks "$(cat "$home/.codex/config.toml" 2>/dev/null)" "rk_signed_in_device"
check "a run with no terminal asks for an explicit key" has "$out" "No controlling terminal"

home="$work/relative-xdg"
pty_install "$home" '\n' -- --claude >/dev/null
mkdir -p "$home/repo"
(cd "$home/repo" && printf 'rk_pasted_relative_xdg\n' | env HOME="$home" XDG_CACHE_HOME="$home/.cache" TMPDIR="$work/tmp" PATH="$test_path" NO_COLOR=1 \
  FAKE_STATE_DIR="$home/state" WEAVE_APP_URL="https://app.test" XDG_CONFIG_HOME=.config \
  script -qe -c "bash $(printf '%q' "$installer") --opencode --scope user --email dev@example.com --base-url http://127.0.0.1:9" /dev/null >/dev/null 2>&1)
check "a relative XDG_CONFIG_HOME does not get the signed-in key" lacks "$(cat "$home/repo/.config/opencode/opencode.json" 2>/dev/null)" "rk_signed_in_device"

home="$work/absolute-xdg"
pty_install "$home" '\n' -- --claude >/dev/null
mkdir -p "$home/repo"
(cd "$home/repo" && printf 'rk_pasted_absolute_xdg\n' | env HOME="$home" XDG_CACHE_HOME="$home/.cache" TMPDIR="$work/tmp" PATH="$test_path" NO_COLOR=1 \
  FAKE_STATE_DIR="$home/state" WEAVE_APP_URL="https://app.test" XDG_CONFIG_HOME="$home/repo/.config" \
  script -qe -c "bash $(printf '%q' "$installer") --opencode --scope user --email dev@example.com --base-url http://127.0.0.1:9" /dev/null >/dev/null 2>&1)
check "an XDG_CONFIG_HOME inside a checkout does not get the signed-in key" lacks "$(cat "$home/repo/.config/opencode/opencode.json" 2>/dev/null)" "rk_signed_in_device"

home="$work/absolute-copilot-home"
pty_install "$home" '\n' -- --claude >/dev/null
mkdir -p "$home/repo"
(cd "$home/repo" && printf 'rk_pasted_copilot_home\n' | env HOME="$home" XDG_CACHE_HOME="$home/.cache" TMPDIR="$work/tmp" PATH="$test_path" NO_COLOR=1 \
  FAKE_STATE_DIR="$home/state" WEAVE_APP_URL="https://app.test" COPILOT_HOME="$home/repo/.copilot" \
  script -qe -c "bash $(printf '%q' "$installer") --copilot --scope user --email dev@example.com --base-url http://127.0.0.1:9" /dev/null >/dev/null 2>&1)
check "a COPILOT_HOME inside a checkout does not get the signed-in key" lacks "$(cat "$home/repo/.copilot/providers.json" 2>/dev/null)" "rk_signed_in_device"

home="$work/fresh-absolute-xdg"
mkdir -p "$home/repo" "$home/state"
out="$(cd "$home/repo" && printf 'rk_pasted_fresh_xdg\n' | env HOME="$home" XDG_CACHE_HOME="$home/.cache" TMPDIR="$work/tmp" PATH="$test_path" NO_COLOR=1 \
  FAKE_STATE_DIR="$home/state" WEAVE_APP_URL="https://app.test" XDG_CONFIG_HOME="$home/repo/.config" \
  script -qe -c "bash $(printf '%q' "$installer") --opencode --scope user --email dev@example.com --base-url http://127.0.0.1:9" /dev/null 2>&1 | tr -d '\r')"
check "an XDG_CONFIG_HOME inside a checkout is not offered sign-in" lacks "$out" "Sign in to Weave in your browser"
check "an XDG_CONFIG_HOME inside a checkout does not contact the app" eq "$(cat "$home/state/polls" 2>/dev/null || echo none)" "none"
check "an XDG_CONFIG_HOME inside a checkout takes a pasted key" has "$(cat "$home/repo/.config/opencode/opencode.json" 2>/dev/null)" "rk_pasted_fresh_xdg"
check "an XDG_CONFIG_HOME inside a checkout leaves no machine key" eq "$(cat "$home/.weave/router-keys" 2>/dev/null || echo none)" "none"

home="$work/fresh-project"
mkdir -p "$home/repo" "$home/state" && git -C "$home/repo" init -q
out="$(cd "$home/repo" && printf 'rk_pasted_fresh_project\n' | env HOME="$home" XDG_CACHE_HOME="$home/.cache" TMPDIR="$work/tmp" PATH="$test_path" NO_COLOR=1 \
  FAKE_STATE_DIR="$home/state" WEAVE_APP_URL="https://app.test" \
  script -qe -c "bash $(printf '%q' "$installer") --codex --scope project --email dev@example.com --base-url http://127.0.0.1:9" /dev/null 2>&1 | tr -d '\r')"
check "a project install on a new machine is not offered sign-in" lacks "$out" "Sign in to Weave in your browser"
check "a project install on a new machine takes a pasted key" has "$(cat "$home/repo/.codex/config.toml" 2>/dev/null)" "rk_pasted_fresh_project"
check "a project install on a new machine leaves no machine key" eq "$(cat "$home/.weave/router-keys" 2>/dev/null || echo none)" "none"

home="$work/default-opencode"
pty_install "$home" '\n' -- --claude >/dev/null
out="$(pty_install "$home" '' -- --opencode)"
check "OpenCode in its default config home reuses the signed-in key" has "$(cat "$home/.config/opencode/opencode.json" 2>/dev/null)" "rk_signed_in_device"

home="$work/other-router"
pty_install "$home" '\n' -- --claude >/dev/null
printf 'http://127.0.0.1:8 rk_signed_in_device\n' >"$home/.weave/router-keys"
rm -f "$home/state/polls"
out="$(pty_install "$home" 'n\nrk_pasted_other_router\n' -- --codex)"
check "a key signed in for another router is not reused" has "$out" "Sign in to Weave in your browser"
check "a key signed in for another router stays out of the config" lacks "$(cat "$home/.codex/config.toml" 2>/dev/null)" "rk_signed_in_device"

home="$work/two-routers"
mkdir -p "$home/.weave"
printf 'http://127.0.0.1:8 rk_other_router\n' >"$home/.weave/router-keys"
pty_install "$home" '\n' -- --claude >/dev/null
check "signing in for one router keeps the key saved for another" has "$(cat "$home/.weave/router-keys")" "http://127.0.0.1:8 rk_other_router"
check "signing in saves the key for the Weave app that issued it" has "$(cat "$home/.weave/router-keys")" "https://app.test rk_signed_in_device"
check "signing in saves the key for this router too" has "$(cat "$home/.weave/router-keys")" "http://127.0.0.1:9 rk_signed_in_device"

home="$work/self-hosted"
mkdir -p "$home/state"
out="$(printf 'rk_self_hosted\n' | env HOME="$home" XDG_CACHE_HOME="$home/.cache" TMPDIR="$work/tmp" PATH="$test_path" NO_COLOR=1 \
  FAKE_STATE_DIR="$home/state" WEAVE_APP_URL="" \
  script -qe -c "bash $(printf '%q' "$installer") --claude --scope user --email dev@example.com --base-url http://127.0.0.1:9" /dev/null 2>&1 | tr -d '\r')"
check "a self-hosted router without WEAVE_APP_URL keeps the paste prompt" lacks "$out" "Sign in to Weave"

home="$work/plain-http"
out="$(pty_install "$home" '\nrk_pasted_plain_http\n' WEAVE_APP_URL=http://user:s3cret@app.test -- --claude)"
check "a rejected Weave app URL is not printed" lacks "$out" "s3cret"
check "a plain-http Weave app is not used for sign-in" eq "$(cat "$home/state/polls" 2>/dev/null || echo none)" "none"
check "a plain-http Weave app falls back to pasting" eq "$(installed_key "$home/.claude/settings.json")" "rk_pasted_plain_http"

home="$work/zero-padded"
out="$(pty_install "$home" '\nrk_pasted_zero_padded\n' FAKE_INTERVAL=0001 FAKE_EXPIRES_IN=0009 -- --claude)"
check "zero-padded timings still sign in" eq "$(installed_key "$home/.claude/settings.json")" "rk_signed_in_device"
check "zero-padded timings do not break arithmetic" lacks "$out" "value too great for base"

home="$work/oversized-timing"
long_zeros="$(printf '%0100000d' 0)"
started=$SECONDS
out="$(pty_install "$home" '\nrk_pasted_oversized\n' "FAKE_INTERVAL=${long_zeros}1" -- --claude)"
check "oversized timings fall back to the default quickly" eq "$((SECONDS - started < 20))" "1"
check "oversized timings still sign in" eq "$(installed_key "$home/.claude/settings.json")" "rk_signed_in_device"

home="$work/bad-key"
out="$(pty_install "$home" '\nrk_pasted_after_bad_key\n' 'FAKE_ROUTER_KEY=rk_x\\r\\nX-Injected: 1' -- --claude)"
check "a malformed issued key is not installed" eq "$(installed_key "$home/.claude/settings.json")" "rk_pasted_after_bad_key"
check "a malformed issued key does not claim a linked device" lacks "$out" "Usage from all your machines"

home="$work/http-approval"
out="$(pty_install "$home" '\nrk_pasted_http_approval\n' FAKE_VERIFY_URI=http://approve.test/start/device -- --claude)"
check "a plain-http approval page is never opened" eq "$(cat "$home/state/opened" 2>/dev/null || echo none)" "none"
check "a plain-http approval page falls back to pasting" eq "$(installed_key "$home/.claude/settings.json")" "rk_pasted_http_approval"

home="$work/http-router"
pty_base_url="http://router.test"
out="$(pty_install "$home" '\nrk_pasted_http_router\n' -- --claude)"
pty_base_url="http://127.0.0.1:9"
check "a plain-http router is not offered a browser-issued key" eq "$(cat "$home/state/polls" 2>/dev/null || echo none)" "none"
check "a plain-http router falls back to pasting" eq "$(installed_key "$home/.claude/settings.json")" "rk_pasted_http_router"

home="$work/crlf-jq"
out="$(pty_install "$home" '\nrk_pasted_crlf\n' "PATH=$crlf_bin:$test_path" -- --claude)"
check "a CRLF jq still signs in" eq "$(installed_key "$home/.claude/settings.json")" "rk_signed_in_device"

home="$work/revoked"
pty_install "$home" '\n' -- --claude >/dev/null
out="$(pty_install "$home" 'rk_pasted_after_revoke\n' FAKE_REVOKED_KEY=rk_signed_in_device -- --codex)"
check "a revoked machine key is replaced by a pasted key" has "$(cat "$home/.codex/config.toml" 2>/dev/null)" "rk_pasted_after_revoke"
check "a revoked machine key is removed from the machine cache" lacks "$(cat "$home/.weave/router-keys" 2>/dev/null)" "rk_signed_in_device"
rm -f "$home/state/polls"
out="$(pty_install "$home" 'n\nrk_pasted_opencode\n' FAKE_REVOKED_KEY=rk_signed_in_device -- --opencode)"
check "a later client does not reuse the revoked machine key" has "$(cat "$home/.config/opencode/opencode.json" 2>/dev/null)" "rk_pasted_opencode"
check "a later client is not asked to replace the revoked key" lacks "$out" "was rejected"

home="$work/rejected-at-sign-in"
out="$(pty_install "$home" '\nrk_pasted_after_sign_in\n' FAKE_REVOKED_KEY=rk_signed_in_device -- --claude)"
check "a freshly signed-in key the router rejects was the key sign-in installed" eq "$(installed_key "$home/.claude/settings.json")" "rk_signed_in_device"
check "a freshly signed-in key the router rejects is not left in the machine cache" lacks "$(cat "$home/.weave/router-keys" 2>/dev/null)" "rk_signed_in_device"

home="$work/rejected-elsewhere"
mkdir -p "$home/.weave" "$home/state"
(umask 077 && printf 'https://other-app.test rk_signed_in_device\n' >"$home/.weave/router-keys")
pty_install "$home" '\n' -- --claude >/dev/null
out="$(pty_install "$home" 'rk_pasted_after_revoke\n' FAKE_REVOKED_KEY=rk_signed_in_device -- --codex)"
check "a key one deployment rejects stays saved for another deployment" has "$(cat "$home/.weave/router-keys")" "https://other-app.test rk_signed_in_device"
check "a key one deployment rejects leaves that deployment's cache lines" lacks "$(grep -v other-app "$home/.weave/router-keys")" "rk_signed_in_device"

home="$work/rotate"
pty_install "$home" '\n' -- --claude >/dev/null
rm -f "$home/state/polls"
out="$(pty_install "$home" 'rk_rotated\n' -- --codex --rotate-key)"
check "--rotate-key on a signed-in machine is not offered sign-in" lacks "$out" "Sign in to Weave in your browser"
check "--rotate-key does not sign in again and revoke the machine's key" eq "$(cat "$home/state/polls" 2>/dev/null || echo none)" "none"
check "--rotate-key takes a pasted key" has "$(cat "$home/.codex/config.toml" 2>/dev/null)" "rk_rotated"
check "--rotate-key keeps the machine's key saved" has "$(cat "$home/.weave/router-keys")" "rk_signed_in_device"

home="$work/router-alias"
pty_install "$home" '\n' -- --claude >/dev/null
rm -f "$home/state/polls"
pty_base_url="http://127.0.0.2:9"
out="$(pty_install "$home" 'rk_pasted_alias\n' -- --codex)"
pty_base_url="http://127.0.0.1:9"
check "another router URL for the same Weave app does not sign in again" eq "$(cat "$home/state/polls" 2>/dev/null || echo none)" "none"
check "another self-hosted router URL never gets the machine key" lacks "$(cat "$home/.codex/config.toml" 2>/dev/null)" "rk_signed_in_device"
check "another self-hosted router URL takes a pasted key" has "$(cat "$home/.codex/config.toml" 2>/dev/null)" "rk_pasted_alias"

home="$work/hosted-app-override"
mkdir -p "$home/.weave" "$home/state"
(umask 077 && printf 'https://app.weaveos.com rk_hosted_machine\n' >"$home/.weave/router-keys")
out="$(pty_install "$home" 'rk_pasted_override\n' WEAVE_APP_URL=https://app.weaveos.com -- --codex)"
check "a self-hosted router naming the hosted app takes a pasted key" has "$(cat "$home/.codex/config.toml" 2>/dev/null)" "rk_pasted_override"
check "naming the hosted app does not send its key to a self-hosted router" lacks "$(cat "$home/.codex/config.toml" 2>/dev/null)" "rk_hosted_machine"

home="$work/hosted-app-override-legacy"
mkdir -p "$home/.weave" "$home/state"
(umask 077 && printf 'https://router.weaveos.com rk_legacy_hosted\n' >"$home/.weave/router-keys")
out="$(pty_install "$home" 'rk_pasted_legacy\n' WEAVE_APP_URL=https://app.weaveos.com -- --codex)"
check "a self-hosted router with a hosted key saved by router alias takes a pasted key" has "$(cat "$home/.codex/config.toml" 2>/dev/null)" "rk_pasted_legacy"
check "a hosted key saved by router alias is not revoked by another sign-in" eq "$(cat "$home/state/polls" 2>/dev/null || echo none)" "none"
check "a hosted key saved by router alias is not sent to a self-hosted router" lacks "$(cat "$home/.codex/config.toml" 2>/dev/null)" "rk_legacy_hosted"

home="$work/unknown-router-rejects"
pty_install "$home" '\n' -- --claude >/dev/null
pty_install "$home" '' -- --codex >/dev/null
pty_base_url="http://127.0.0.2:9"
out="$(pty_install "$home" 'rk_pasted_unknown\n' FAKE_REVOKED_KEY=rk_signed_in_device -- --codex)"
pty_base_url="http://127.0.0.1:9"
check "a 401 from a router the key was not signed in through keeps the machine key" has "$(cat "$home/.weave/router-keys")" "https://app.test rk_signed_in_device"

home="$work/legacy-entry"
mkdir -p "$home/.weave" "$home/state"
(umask 077 && printf 'http://127.0.0.1:9 rk_legacy_entry\n' >"$home/.weave/router-keys")
out="$(pty_install "$home" '' -- --codex)"
check "a key an older installer saved by router URL is still reused" has "$(cat "$home/.codex/config.toml" 2>/dev/null)" "rk_legacy_entry"
check "a key saved by router URL does not trigger sign-in" eq "$(cat "$home/state/polls" 2>/dev/null || echo none)" "none"

home="$work/stale-alias-line"
mkdir -p "$home/.weave" "$home/state"
(umask 077 && printf 'http://127.0.0.2:9 rk_stale_alias\n' >"$home/.weave/router-keys")
pty_install "$home" '\n' -- --claude >/dev/null
rm -f "$home/state/polls"
pty_base_url="http://127.0.0.2:9"
out="$(pty_install "$home" '' -- --codex)"
pty_base_url="http://127.0.0.1:9"
check "a key an older installer saved for another alias does not shadow the app's key" has "$(cat "$home/.codex/config.toml" 2>/dev/null)" "rk_signed_in_device"

home="$work/legacy-hosted-alias"
mkdir -p "$home/.weave" "$home/state"
(umask 077 && printf 'https://router.workweave.ai rk_legacy_hosted\n' >"$home/.weave/router-keys")
pty_base_url="https://router.weaveos.com"
out="$(pty_install "$home" '' -- --codex)"
pty_base_url="http://127.0.0.1:9"
check "a key an older installer saved for another hosted router alias is reused" has "$(cat "$home/.codex/config.toml" 2>/dev/null)" "rk_legacy_hosted"
check "a key saved for another hosted alias does not trigger sign-in" eq "$(cat "$home/state/polls" 2>/dev/null || echo none)" "none"

home="$work/http-alias"
pty_install "$home" '\n' -- --claude >/dev/null
pty_base_url="http://router.test"
out="$(pty_install "$home" 'rk_pasted_http_alias\n' -- --codex)"
pty_base_url="http://127.0.0.1:9"
check "a plain-http router never gets the machine key" lacks "$(cat "$home/.codex/config.toml" 2>/dev/null)" "rk_signed_in_device"
check "a plain-http router takes a pasted key" has "$(cat "$home/.codex/config.toml" 2>/dev/null)" "rk_pasted_http_alias"

home="$work/forbidden"
pty_install "$home" '\n' -- --claude >/dev/null
out="$(pty_install "$home" '' FAKE_FORBIDDEN_KEY=rk_signed_in_device -- --codex)"
check "a 403 from the router is reported as a key it does not serve" has "$out" "does not serve this key"
check "a key one router does not serve stays in the machine cache" has "$(cat "$home/.weave/router-keys")" "rk_signed_in_device"

home="$work/self-hosted-no-app"
pty_install "$home" '\n' -- --claude >/dev/null
rm -f "$home/state/polls"
out="$(pty_install "$home" '' WEAVE_APP_URL= -- --codex)"
check "a later run without WEAVE_APP_URL reuses the router's machine key" has "$(cat "$home/.codex/config.toml" 2>/dev/null)" "rk_signed_in_device"

echo
echo "device sign-in: $pass passed, $fail failed"
[ "$fail" -eq 0 ]
