#!/usr/bin/env bash
#
# Regression tests for Claude Code key reuse, --rotate-key, and `update`.
#
# Fully offline: an isolated $HOME keeps real config untouched and a fake curl
# (always exit 22) stands in for the /health + /validate probes, so no case
# reaches the network. Run directly or via `make test-install`.

set -uo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
installer="${INSTALLER:-$script_dir/../install.sh}"
uninstaller="${UNINSTALLER:-$script_dir/../uninstall.sh}"
[ -f "$installer" ] || { echo "cannot find installer at $installer" >&2; exit 1; }
[ -f "$uninstaller" ] || { echo "cannot find uninstaller at $uninstaller" >&2; exit 1; }

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

fake_bin="$work/bin"
mkdir -p "$fake_bin"
printf '%s\n' '#!/usr/bin/env bash' 'exit 22' >"$fake_bin/curl"
chmod +x "$fake_bin/curl"
# shellcheck disable=SC2016 # Preserve the stub's literal $1 for its execution.
printf '%s\n' '#!/usr/bin/env bash' 'if [ "${1:-}" = "--version" ]; then echo "2.0.18"; fi' >"$fake_bin/opencode"
chmod +x "$fake_bin/opencode"
test_path="$fake_bin:$PATH"

pass=0
fail=0
ok() { echo "  ok   $1"; pass=$((pass + 1)); }
no() { echo "  FAIL $1"; echo "         expected: $2"; echo "         actual:   $3"; fail=$((fail + 1)); }

check() { # check <name> <actual> <expected>
  if [ "$2" = "$3" ]; then ok "$1"; else no "$1" "$3" "$2"; fi
}

reject_bin="$work/reject-bin"
mkdir -p "$reject_bin"
cat >"$reject_bin/curl" <<'FAKE_CURL'
#!/usr/bin/env bash
url="${!#}" header=""
while [ $# -gt 0 ]; do
  case "$1" in
    --header|-H) header="$2"; shift ;;
  esac
  shift
done
case "$url" in
  */health)
    [ -z "${TERMINATE_INSTALLER_ON_HEALTH:-}" ] || kill -TERM "$PPID"
    exit 0
    ;;
  */validate)
    case "$header" in
      @-) headers="$(cat)" ;;
      @*) headers="$(cat "${header#@}")" ;;
      *) exit 99 ;;
    esac
    status=200
    case "$headers" in *rk_bad*) status="${REJECT_STATUS:-401}" ;; esac
    if [ -n "${LATE_REJECT_FILE:-}" ]; then
      if [ -f "$LATE_REJECT_FILE" ]; then status=401; else : >"$LATE_REJECT_FILE"; fi
    fi
    printf '%s' "$status"
    [ "$status" = 200 ] || exit 22
    ;;
esac
FAKE_CURL
chmod +x "$reject_bin/curl"

rotation_run() {
  local home="$1"; shift
  HOME="$home" XDG_CACHE_HOME="$home/.cache" PATH="$reject_bin:$test_path" NO_COLOR=1 \
    WEAVE_ROUTER_KEY="${ROTATION_KEY:-rk_bad}" REJECT_STATUS="${REJECT_STATUS:-401}" LATE_REJECT_FILE="${LATE_REJECT_FILE:-}" \
    TERMINATE_INSTALLER_ON_HEALTH="${TERMINATE_INSTALLER_ON_HEALTH:-}" \
    bash "$installer" "$@" --base-url http://127.0.0.1:9 </dev/null >"$work/rotation-output" 2>&1
}

file_hash() { sha256sum "$1" | awk '{print $1}'; }
listing() { find "$@" -print 2>/dev/null | LC_ALL=C sort; }
check_output_redacted() {
  if grep -Fq rk_bad "$work/rotation-output"; then
    no "$1" "rk_bad absent" "rk_bad present"
  else
    ok "$1"
  fi
}

# run <home> [env KEY=...] -- <installer args...>
# Runs the installer with an isolated HOME and no controlling terminal on stdin,
# so any code path that would prompt fails loudly instead of hanging the suite.
run() {
  local home="$1"; shift
  local key=""
  if [ "${1:-}" != "--" ]; then key="$1"; shift; fi
  [ "${1:-}" = "--" ] && shift
  HOME="$home" XDG_CACHE_HOME="$home/.cache" PATH="$test_path" NO_COLOR=1 \
    WEAVE_ROUTER_KEY="$key" \
    bash "$installer" "$@" --base-url http://127.0.0.1:9 </dev/null >/dev/null 2>&1
}

run_with_email() {
  local home="$1"; local flag_email="$2"; shift 2
  HOME="$home" XDG_CACHE_HOME="$home/.cache" PATH="$test_path" NO_COLOR=1 \
    WEAVE_ROUTER_KEY="rk_email" WEAVE_USER_EMAIL="env@example.com" \
    bash "$installer" "$@" --email "$flag_email" --base-url http://127.0.0.1:9 </dev/null >/dev/null 2>&1
}

installed_key() { # installed_key <settings_file>
  jq -r '.env.ANTHROPIC_CUSTOM_HEADERS // ""' "$1" 2>/dev/null \
    | sed -n 's/^X-Weave-Router-Key: //p'
}

installed_email() { # installed_email <settings_file>
  jq -r '.env.ANTHROPIC_CUSTOM_HEADERS // ""' "$1" 2>/dev/null \
    | sed -n 's/^X-Weave-User-Email: //p'
}

# Per-target readers for the same key, each pulling from where that client's
# install actually stores it. Deliberately independent of install.sh's own
# parsers: a test that reused them would pass even if both sides were wrong.
codex_key() { # codex_key <config.toml>
  sed -n 's/.*"X-Weave-Router-Key"[[:space:]]*=[[:space:]]*"\([^"]*\)".*/\1/p' "$1" 2>/dev/null | head -n 1
}

opencode_key() { # opencode_key <opencode.json>
  jq -r '.provider.weave.options.headers["X-Weave-Router-Key"] // ""' "$1" 2>/dev/null
}

pi_key() { # pi_key <models.json>
  jq -r '.providers.weave.headers["X-Weave-Router-Key"] // ""' "$1" 2>/dev/null
}

codex_base() { # codex_base <config.toml>
  sed -n 's/^[[:space:]]*base_url[[:space:]]*=[[:space:]]*"\([^"]*\)".*/\1/p' "$1" 2>/dev/null | head -n 1
}

echo "install.sh key reuse"

# ---------- user scope ----------

home="$work/user"; mkdir -p "$home"
settings="$home/.claude/settings.json"

run "$home" rk_first -- --claude --scope user --quiet --non-interactive
check "first install stores the env key" "$(installed_key "$settings")" "rk_first"

# The complaint this exists for: re-running to pick up new assets must not
# demand the key again. Without read-back this is a hard exit 1.
run "$home" -- --claude --scope user --quiet --non-interactive
check "re-run with no env var succeeds" "$?" 0
check "re-run keeps the installed key" "$(installed_key "$settings")" "rk_first"

# Env must stay the highest-precedence source: a rotated key exported by the
# user cannot be silently ignored in favor of the stale one on disk.
run "$home" rk_second -- --claude --scope user --quiet --non-interactive
check "env key overwrites the installed key" "$(installed_key "$settings")" "rk_second"

email_home="$work/email"; mkdir -p "$email_home"
email_settings="$email_home/.claude/settings.json"
run_with_email "$email_home" "Flag@Example.COM" --claude --scope user --quiet --non-interactive
check "--email overrides the environment email" "$(installed_email "$email_settings")" "flag@example.com"

# A scripted update (MDM, cron) runs with no --email and often no git config.
# It must keep the identity the install planted, not rewrite the headers without it.
run "$email_home" -- update --claude --quiet
check "update keeps the installed email" "$(installed_email "$email_settings")" "flag@example.com"
git_home_email() { HOME="$email_home" git config --global user.email "$1"; }
git_home_email "git@example.com"
run "$email_home" rk_email -- --claude --scope user --quiet --non-interactive
check "re-install prefers the installed email over git config" \
  "$(installed_email "$email_settings")" "flag@example.com"
run_with_email "$email_home" "new@example.com" update --claude --quiet
check "--email on update replaces the installed email" \
  "$(installed_email "$email_settings")" "new@example.com"

# Consent regression: a configured git email is only a suggestion. With no
# explicit choice and nobody to ask, no identity header is written.
git_only_home="$work/git-only"; mkdir -p "$git_only_home"
HOME="$git_only_home" git config --global user.email "dev@example.invalid"
run "$git_only_home" rk_git_only -- --claude --scope user --quiet --non-interactive
check "non-interactive git-email install writes the key" \
  "$(installed_key "$git_only_home/.claude/settings.json")" "rk_git_only"
check "non-interactive install ignores git email" \
  "$(installed_email "$git_only_home/.claude/settings.json")" ""
check "non-interactive install writes no email header" \
  "$(jq -r '.env.ANTHROPIC_CUSTOM_HEADERS // ""' "$git_only_home/.claude/settings.json" 2>/dev/null | grep -c '^X-Weave-User-Email:')" 0

explicit_flag_home="$work/explicit-flag"; mkdir -p "$explicit_flag_home"
HOME="$explicit_flag_home" git config --global user.email "git@example.invalid"
HOME="$explicit_flag_home" XDG_CACHE_HOME="$explicit_flag_home/.cache" PATH="$test_path" NO_COLOR=1 \
  WEAVE_ROUTER_KEY="rk_explicit_flag" \
  bash "$installer" --claude --scope user --quiet --non-interactive --email flag@example.invalid \
  --base-url http://127.0.0.1:9 </dev/null >/dev/null 2>&1
check "non-interactive install honours --email" \
  "$(installed_email "$explicit_flag_home/.claude/settings.json")" "flag@example.invalid"

explicit_env_home="$work/explicit-env"; mkdir -p "$explicit_env_home"
HOME="$explicit_env_home" git config --global user.email "git@example.invalid"
HOME="$explicit_env_home" XDG_CACHE_HOME="$explicit_env_home/.cache" PATH="$test_path" NO_COLOR=1 \
  WEAVE_ROUTER_KEY="rk_explicit_env" WEAVE_USER_EMAIL="env@example.invalid" \
  bash "$installer" --claude --scope user --quiet --non-interactive \
  --base-url http://127.0.0.1:9 </dev/null >/dev/null 2>&1
check "non-interactive install honours WEAVE_USER_EMAIL" \
  "$(installed_email "$explicit_env_home/.claude/settings.json")" "env@example.invalid"

if command -v setsid >/dev/null 2>&1; then
  no_tty_home="$work/no-tty"; mkdir -p "$no_tty_home"
  HOME="$no_tty_home" git config --global user.email "dev@example.invalid"
  HOME="$no_tty_home" XDG_CACHE_HOME="$no_tty_home/.cache" PATH="$test_path" NO_COLOR=1 \
    WEAVE_ROUTER_KEY="rk_no_tty" \
    setsid -w bash "$installer" --claude --scope user --base-url http://127.0.0.1:9 </dev/null >/dev/null 2>&1
  check "unopenable tty install writes the key" \
    "$(installed_key "$no_tty_home/.claude/settings.json")" "rk_no_tty"
  check "unopenable tty install ignores git email" \
    "$(installed_email "$no_tty_home/.claude/settings.json")" ""
else
  echo "  skip unopenable tty email case (setsid unavailable)"
fi

# --rotate-key deliberately skips read-back. With no env and no tty there is
# nothing to rotate to, so it must fail rather than reuse or hang.
run "$home" -- --claude --scope user --quiet --non-interactive --rotate-key
check "--rotate-key with no key source fails" "$?" 1
check "--rotate-key failure leaves the key intact" "$(installed_key "$settings")" "rk_second"

# --rotate-key is the explicit replacement path, so the replacement is checked
# before the working config can be overwritten or partially refreshed.
rotation_snapshot() {
  local home="$1"
  {
    file_hash "$home/.claude/settings.json"
    [ ! -f "$home/.claude/.weave-parked.json" ] || file_hash "$home/.claude/.weave-parked.json"
  } | tr '\n' ' '
}

rotate_home="$work/rotate-reject"; mkdir -p "$rotate_home"
rotate_settings="$rotate_home/.claude/settings.json"
run "$rotate_home" rk_good -- --claude --scope user --quiet --non-interactive
printf '%s\n' '{"direct":"kept"}' >"$rotate_home/.claude/.weave-parked.json"
rotate_before="$(rotation_snapshot "$rotate_home")"
rotate_listing="$(listing "$rotate_home")"
rotation_run "$rotate_home" --claude --scope user --non-interactive --rotate-key
check "rotation: 401 exits 3 before writing" "$?" 3
check "rotation: 401 keeps the working key" "$(installed_key "$rotate_settings")" "rk_good"
check "rotation: 401 leaves Claude files byte-identical" "$(rotation_snapshot "$rotate_home")" "$rotate_before"
check "rotation: 401 creates no files" "$(listing "$rotate_home")" "$rotate_listing"
check_output_redacted "rotation: rejected key is not printed"

REJECT_STATUS=403 rotation_run "$rotate_home" --claude --scope user --non-interactive --rotate-key
check "rotation: 403 exits 3 before writing" "$?" 3
check "rotation: 403 leaves Claude files byte-identical" "$(rotation_snapshot "$rotate_home")" "$rotate_before"

rotation_run "$rotate_home" --claude --scope user --non-interactive --quiet --rotate-key
check "rotation: --quiet rejection still exits 3" "$?" 3
check "rotation: --quiet rejection leaves Claude files byte-identical" "$(rotation_snapshot "$rotate_home")" "$rotate_before"

if command -v setsid >/dev/null 2>&1; then
  HOME="$rotate_home" XDG_CACHE_HOME="$rotate_home/.cache" PATH="$reject_bin:$test_path" NO_COLOR=1 \
    WEAVE_ROUTER_KEY=rk_bad setsid -w bash "$installer" --rotate-key \
    --base-url http://127.0.0.1:9 </dev/null >"$work/rotation-output" 2>&1
  check "rotation: default-mode rejection exits 3" "$?" 3
  check "rotation: default-mode rejection leaves Claude files byte-identical" "$(rotation_snapshot "$rotate_home")" "$rotate_before"
  check_output_redacted "rotation: default-mode rejected key is not printed"
else
  echo "  skip default-mode rotation rejection case (setsid unavailable)"
fi

if command -v script >/dev/null 2>&1 && script --version 2>/dev/null | grep -q util-linux; then
  prompt_bin="$work/prompt-bin"
  mkdir -p "$prompt_bin"
  printf '%s\n' '#!/usr/bin/env bash' 'echo jq-1.5' >"$prompt_bin/jq"
  chmod +x "$prompt_bin/jq"
  printf 'rk_bad\n' | env HOME="$rotate_home" XDG_CACHE_HOME="$rotate_home/.cache" \
    PATH="$prompt_bin:$reject_bin:$test_path" NO_COLOR=1 WEAVE_ROUTER_KEY= WEAVE_APP_URL=https://app.test \
    script -qec "exec bash $(printf '%q' "$installer") --claude --scope user --rotate-key --base-url http://127.0.0.1:9" \
    /dev/null >"$work/rotation-output" 2>&1
  check "rotation: a pasted key is rejected before jq bootstrap" "${PIPESTATUS[1]}" 3
  check "rotation: a rejected paste leaves Claude files byte-identical" "$(rotation_snapshot "$rotate_home")" "$rotate_before"
  check "rotation: a rejected paste creates no files" "$(listing "$rotate_home")" "$rotate_listing"
fi

late_reject_home="$work/rotate-late-reject"; mkdir -p "$late_reject_home"
run "$late_reject_home" rk_good -- --claude --scope user --quiet --non-interactive
printf '%s\n' '{"direct":"kept"}' >"$late_reject_home/.claude/.weave-parked.json"
late_reject_before="$(rotation_snapshot "$late_reject_home")"
LATE_REJECT_FILE="$work/late-reject-seen" ROTATION_KEY=rk_new rotation_run "$late_reject_home" --claude --scope user --non-interactive --rotate-key
check "rotation: post-write rejection exits 3" "$?" 3
check "rotation: post-write rejection restores Claude files" "$(rotation_snapshot "$late_reject_home")" "$late_reject_before"
check "rotation: post-write rejection restores the key" "$(installed_key "$late_reject_home/.claude/settings.json")" "rk_good"

interrupt_home="$work/rotate-interrupt"; mkdir -p "$interrupt_home"
run "$interrupt_home" rk_good -- --claude --scope user --quiet --non-interactive
interrupt_before="$(rotation_snapshot "$interrupt_home")"
TERMINATE_INSTALLER_ON_HEALTH=1 ROTATION_KEY=rk_new rotation_run "$interrupt_home" --claude --scope user --non-interactive --rotate-key
check "rotation: interrupted after writing exits nonzero" "$?" 130
check "rotation: interrupted after writing restores Claude files" "$(rotation_snapshot "$interrupt_home")" "$interrupt_before"
check "rotation: interrupted after writing restores the key" "$(installed_key "$interrupt_home/.claude/settings.json")" "rk_good"

unreachable_home="$work/rotate-unreachable"; mkdir -p "$unreachable_home"
run "$unreachable_home" rk_good -- --claude --scope user --quiet --non-interactive
run "$unreachable_home" rk_new -- --claude --scope user --quiet --non-interactive --rotate-key
check "rotation: unreachable router still rotates" "$?" 0
check "rotation: unreachable router writes the new key" "$(installed_key "$unreachable_home/.claude/settings.json")" "rk_new"

setup_home="$work/rotate-setup"; mkdir -p "$setup_home"
run "$setup_home" rk_good -- --claude --scope user --quiet --non-interactive
run "$setup_home" rk_good -- --codex --scope user --quiet --non-interactive
setup_before="$(file_hash "$setup_home/.claude/settings.json") $(file_hash "$setup_home/.codex/config.toml")"
rotation_run "$setup_home" setup --claude --codex --scope user --non-interactive --rotate-key
check "rotation: setup rejection exits 3" "$?" 3
check "rotation: setup rejection writes neither client" \
  "$(file_hash "$setup_home/.claude/settings.json") $(file_hash "$setup_home/.codex/config.toml")" "$setup_before"

# ---------- project scope ----------
#
# The key lives in the gitignored settings.local.json here, not settings.json,
# so read-back has to look in a different place than user scope.

proj_home="$work/project-home"; proj="$work/project"
mkdir -p "$proj_home" "$proj"
git -C "$proj" init -q .
local_settings="$proj/.claude/settings.local.json"

( cd "$proj" && run "$proj_home" rk_proj -- --claude --scope project --quiet --non-interactive )
check "project install stores the key locally" "$(installed_key "$local_settings")" "rk_proj"
( cd "$proj" && run "$proj_home" -- --claude --scope project --quiet --non-interactive )
check "project re-run reuses settings.local.json key" "$(installed_key "$local_settings")" "rk_proj"
# Project uninstall must remove both the active router config and the private
# endpoint marker without touching unrelated Claude settings.
project_settings="$proj/.claude/settings.json"
printf '%s\n' '{"model":"opus[1m]","hooks":{"PostToolUse":[{"hooks":[{"type":"command","command":"telemetry"}]}]}}' >"$project_settings"
( cd "$proj" && run "$proj_home" rk_proj -- --claude --scope project --quiet --non-interactive )
check "project install writes the endpoint marker" \
  "$(jq -r '.env.WEAVE_ROUTER_BASE_URL // ""' "$local_settings")" "http://127.0.0.1:9"

jq '.env.KEEP_ME = "preserve"' "$local_settings" >"$local_settings.tmp" && mv "$local_settings.tmp" "$local_settings"
( cd "$proj" && HOME="$proj_home" PATH="$test_path" NO_COLOR=1 \
    bash "$uninstaller" --claude --scope project </dev/null >/dev/null 2>&1 )
check "project uninstall succeeds" "$?" 0
check "project uninstall removes the endpoint marker" \
  "$(jq -r '.env.WEAVE_ROUTER_BASE_URL // ""' "$local_settings")" ""
check "project uninstall removes the router key" "$(installed_key "$local_settings")" ""
check "project uninstall preserves unrelated local env" \
  "$(jq -r '.env.KEEP_ME // ""' "$local_settings")" "preserve"
check "project uninstall preserves the model" \
  "$(jq -r '.model // ""' "$project_settings")" "opus[1m]"
check "project uninstall preserves hooks" \
  "$(jq -r '.hooks.PostToolUse[0].hooks[0].command // ""' "$project_settings")" "telemetry"

# Repeating uninstall is a supported no-op and must not remove the unrelated
# local setting left above.
( cd "$proj" && HOME="$proj_home" PATH="$test_path" NO_COLOR=1 \
    bash "$uninstaller" --claude --scope project </dev/null >/dev/null 2>&1 )
check "project uninstall is idempotent" "$?" 0
check "second uninstall preserves unrelated local env" \
  "$(jq -r '.env.KEEP_ME // ""' "$local_settings")" "preserve"

# ---------- update ----------

upd_home="$work/update"; mkdir -p "$upd_home"
upd_settings="$upd_home/.claude/settings.json"

# update against a machine with no install must error, not prompt or no-op.
run "$upd_home" -- update --claude
check "update with no installed key errors" "$?" 1
if [ ! -f "$upd_settings" ]; then
  ok "update with no key wrote no settings"
else
  no "update with no key wrote no settings" "no settings.json" "file exists"
fi

run "$upd_home" rk_upd -- --claude --scope user --quiet --non-interactive
# The fake curl rejects /validate, and update treats that as fatal (unlike
# install's warn) so cron catches a revoked key instead of logging past it.
run "$upd_home" -- update --claude
check "update surfaces a rejected key as an error" "$?" 1
check "update still refreshed the config" "$(installed_key "$upd_settings")" "rk_upd"

# --quiet downgrades the message to a warning but must not downgrade the exit
# code: a cron job checks $? for success, and a scheduled run that reports 0
# here would silently hide a revoked key until the router starts 401ing.
run "$upd_home" -- update --claude --quiet
check "quiet update still exits nonzero on rejection" "$?" 1

# update never prompts, so it has no use for a flag whose whole job is to force
# one. Accepting it silently would look like rotation happened.
run "$upd_home" -- update --claude --rotate-key
check "update rejects --rotate-key" "$?" 2

# update reaches every target now, so an unconfigured one must fail on the
# missing key (1) rather than on the target itself (2, the old gate).
run "$upd_home" -- update --codex
check "update on an uninstalled target errors on the key" "$?" 1

# Update uses the same canonical command roster as install, so it must add a
# newly shipped wrapper to an existing installation.
rm -f "$upd_home/.claude/commands/router-session.md"
run "$upd_home" -- update --claude --quiet
check "update installs a missing slash command" \
  "$([ -f "$upd_home/.claude/commands/router-session.md" ] && echo present || echo absent)" present

# An update removes the router-owned wrapper of a retired directive, in both
# the legacy marker form and the current sidecar form, and keeps a user's own
# command of the same name.
# shellcheck disable=SC2016 # the shipped body holds a literal $ARGUMENTS
retired_body="$(printf '%s\n' '---' 'description: Toggle beta HMM routing for this session.' '---' '' '/beta $ARGUMENTS')"
printf '%s\n<!-- weave-router managed command: beta -->' "$retired_body" >"$upd_home/.claude/commands/beta.md"
run "$upd_home" -- update --claude --quiet
check "update removes a legacy-marker retired /beta wrapper" \
  "$([ -e "$upd_home/.claude/commands/beta.md" ] && echo present || echo absent)" absent
printf '%s\n' "$retired_body" >"$upd_home/.claude/commands/beta.md"
printf 'weave-router managed command: beta\n%s\n' "$retired_body" >"$upd_home/.claude/commands/beta.md.weave-router"
run "$upd_home" -- update --claude --quiet
check "update removes a sidecar-owned retired /beta wrapper" \
  "$([ -e "$upd_home/.claude/commands/beta.md" ] || [ -e "$upd_home/.claude/commands/beta.md.weave-router" ] && echo present || echo absent)" absent
printf '%s\n' '---' 'description: my own beta notes' '---' '' 'summarize the beta plan' >"$upd_home/.claude/commands/beta.md"
run "$upd_home" -- update --claude --quiet
check "update keeps a user-owned /beta command" \
  "$(sed -n '5p' "$upd_home/.claude/commands/beta.md" 2>/dev/null)" "summarize the beta plan"
mv "$upd_home/.claude/commands/beta.md" "$upd_home/my-beta.md"
ln -s "$upd_home/my-beta.md" "$upd_home/.claude/commands/beta.md"
rm -f "$upd_home/.claude/commands/router-session.md"
run "$upd_home" -- update --claude --quiet
check "update continues past a symlinked /beta command" \
  "$([ -f "$upd_home/.claude/commands/router-session.md" ] && echo present || echo absent)" present
check "update leaves a symlinked /beta command in place" \
  "$([ -L "$upd_home/.claude/commands/beta.md" ] && sed -n '5p' "$upd_home/my-beta.md")" "summarize the beta plan"
rm -f "$upd_home/.claude/commands/beta.md" "$upd_home/my-beta.md"

# ---------- command baseline seeding ----------
#
# The statusline's background wrapper refresh only swaps a file whose bytes
# match the last canonical copy. install.sh seeds that baseline so a fresh
# install doesn't burn an interval establishing one. Both sides key the cache
# on the physical command-dir path, so resolve it the same way here — on macOS
# mktemp hands back /var/... for /private/var/....
cmd_dir_real="$(cd "$upd_home/.claude/commands" && pwd -P)"
baseline="$upd_home/.cache/weave-router/commands$(printf '%s' "$cmd_dir_real" | tr -c 'A-Za-z0-9._-' '_')"
if [ -f "$baseline/force-model.md" ] && [ -f "$baseline/router-off.md" ]; then
  ok "install seeds the slash-command baseline"
else
  no "install seeds the slash-command baseline" "canonical wrappers cached" "missing under $baseline"
fi
check "install does not write the retired beta slash command" \
  "$([ -e "$upd_home/.claude/commands/beta.md" ] && echo present || echo absent)" absent
# Baselines are the UNRENDERED canonical files: the refresh renders {{SCOPE}}
# per install, and a pre-rendered baseline would never match upstream.
if grep -q '{{SCOPE}}' "$baseline/router-off.md" 2>/dev/null; then
  ok "seeded baseline keeps the {{SCOPE}} placeholder"
else
  no "seeded baseline keeps the {{SCOPE}} placeholder" "unrendered copy" "placeholder substituted"
fi

# Claude uninstall removes only installer-owned wrappers, including the
# retired /beta wrapper an earlier installer wrote.
uninstall_home="$work/uninstall"; mkdir -p "$uninstall_home"
run "$uninstall_home" rk_uninstall -- --claude --scope user --quiet --non-interactive
printf '%s\n' "$retired_body" >"$uninstall_home/.claude/commands/beta.md"
printf 'weave-router managed command: beta\n%s\n' "$retired_body" >"$uninstall_home/.claude/commands/beta.md.weave-router"
HOME="$uninstall_home" XDG_CACHE_HOME="$uninstall_home/.cache" PATH="$test_path" NO_COLOR=1 \
  bash "$uninstaller" --claude --scope user >/dev/null 2>&1
if [ ! -e "$uninstall_home/.claude/commands/beta.md" ] && [ ! -e "$uninstall_home/.claude/commands/beta.md.weave-router" ]; then
  ok "uninstall removes the retired beta slash command"
else
  no "uninstall removes the retired beta slash command" "file absent" "file remains"
fi

# ---------- update after `off`: parked sidecar key + base URL carry-over ----------
#
# `off` moves the router URL and key header out of settings.json/settings.local.json
# and into .weave-parked.json. A re-run while toggled off must still find the key
# there (not demand a fresh paste) and must not silently retarget the endpoint at
# the hosted default just because --base-url wasn't repeated.
#
# It must also leave the toggle in a coherent state: an update rewrites the full
# router config live, so it re-enables the router and has to consume the sidecar.
# Leaving it behind desyncs the toggle — `status` would keep reporting off while
# traffic routes through the router, and `off` would no-op instead of undoing it.

off_home="$work/off"; mkdir -p "$off_home"
off_settings="$off_home/.claude/settings.json"
off_parked="$off_home/.claude/.weave-parked.json"
custom_url="http://custom-router.internal:9999"

HOME="$off_home" XDG_CACHE_HOME="$off_home/.cache" PATH="$test_path" NO_COLOR=1 \
  WEAVE_ROUTER_KEY="rk_off" \
  bash "$installer" --claude --scope user --quiet --non-interactive --base-url "$custom_url" </dev/null >/dev/null 2>&1
HOME="$off_home" PATH="$test_path" NO_COLOR=1 \
  bash "$installer" off --claude </dev/null >/dev/null 2>&1
check "off parks the router key, not settings.json" "$(installed_key "$off_settings")" ""

# Direct invocation, not the `run` helper — `run` always appends its own
# --base-url, which would make base_url_explicit=true and defeat the very
# carry-over behavior this checks.
HOME="$off_home" XDG_CACHE_HOME="$off_home/.cache" PATH="$test_path" NO_COLOR=1 \
  bash "$installer" update --claude </dev/null >/dev/null 2>&1
check "update while off recovers the parked key into settings.json" \
  "$(installed_key "$off_settings")" "rk_off"
check "update while off preserves the custom base URL, not the hosted default" \
  "$(jq -r '.env.ANTHROPIC_BASE_URL // ""' "$off_settings")" "$custom_url"

# The sidecar has to be gone, or the toggle is desynced from what's live.
if [ ! -f "$off_parked" ]; then
  ok "update while off consumes the parked sidecar"
else
  no "update while off consumes the parked sidecar" "sidecar removed" "file still present"
fi

# The real symptom of a desync: `off` silently no-ops because the stale sidecar
# makes it think it's already off, leaving router config live with no way back.
HOME="$off_home" PATH="$test_path" NO_COLOR=1 \
  bash "$installer" off --claude </dev/null >/dev/null 2>&1
check "off still works after an update that ran while off" \
  "$(installed_key "$off_settings")" ""

# ---------- project scope: update while off must drop the direct override ----------
#
# In project scope `off` parks settings.local.json's env and then overrides
# ANTHROPIC_BASE_URL to Anthropic *in that same file*, since the committed
# settings.json (shared by the team) never carries the off state. write_claude_settings'
# local-file merge has to strip that override same as it strips the old auth
# headers, or it silently wins over the freshly-written router URL and a
# "successful" update leaves Claude Code talking straight to Anthropic.

proj_off_home="$work/project-off"; proj_off="$work/project-off-repo"
mkdir -p "$proj_off_home" "$proj_off"
git -C "$proj_off" init -q .
proj_off_settings="$proj_off/.claude/settings.json"
proj_off_local="$proj_off/.claude/settings.local.json"

( cd "$proj_off" && HOME="$proj_off_home" XDG_CACHE_HOME="$proj_off_home/.cache" PATH="$test_path" NO_COLOR=1 \
    WEAVE_ROUTER_KEY="rk_proj_off" \
    bash "$installer" --claude --scope project --quiet --non-interactive </dev/null >/dev/null 2>&1 )
( cd "$proj_off" && HOME="$proj_off_home" PATH="$test_path" NO_COLOR=1 \
    bash "$installer" off --claude --scope project </dev/null >/dev/null 2>&1 )
check "project off overrides settings.local.json's base URL" \
  "$(jq -r '.env.ANTHROPIC_BASE_URL // ""' "$proj_off_local")" "https://api.anthropic.com"

# The parked file holds the router key, so its ignore rule must survive a
# .gitignore whose last line has no newline.
proj_unterminated_home="$work/project-off-unterminated"; proj_unterminated="$work/project-off-unterminated-repo"
mkdir -p "$proj_unterminated_home" "$proj_unterminated"
git -C "$proj_unterminated" init -q .
( cd "$proj_unterminated" && HOME="$proj_unterminated_home" XDG_CACHE_HOME="$proj_unterminated_home/.cache" PATH="$test_path" NO_COLOR=1 \
    WEAVE_ROUTER_KEY="rk_proj_unterm" \
    bash "$installer" --claude --scope project --quiet --non-interactive </dev/null >/dev/null 2>&1 )
printf '%s' "$(cat "$proj_unterminated/.gitignore")" >"$proj_unterminated/.gitignore.new"
mv "$proj_unterminated/.gitignore.new" "$proj_unterminated/.gitignore"
( cd "$proj_unterminated" && HOME="$proj_unterminated_home" PATH="$test_path" NO_COLOR=1 \
    bash "$installer" off --claude --scope project </dev/null >/dev/null 2>&1 )
check "project off ignores the parked key after an unterminated .gitignore line" \
  "$(grep -cxF .claude/.weave-parked.json "$proj_unterminated/.gitignore")" "1"

( cd "$proj_off" && HOME="$proj_off_home" XDG_CACHE_HOME="$proj_off_home/.cache" PATH="$test_path" NO_COLOR=1 \
    bash "$installer" update --claude --scope project </dev/null >/dev/null 2>&1 )
check "update while off (project scope) recovers the key into settings.local.json" \
  "$(installed_key "$proj_off_local")" "rk_proj_off"
check "update while off (project scope) drops the direct-to-Anthropic override" \
  "$(jq -r '.env.ANTHROPIC_BASE_URL // ""' "$proj_off_local")" ""
check "update while off (project scope) leaves the router URL live in settings.json" \
  "$(jq -r '.env.ANTHROPIC_BASE_URL // ""' "$proj_off_settings")" "https://router.weaveos.com"

# ---------- codex / opencode / pi: the same read-back Claude Code has ----------
#
# These three used to demand the key on every re-run — the installer only ever
# read a key back out of Claude Code's settings. Each stores it somewhere
# different (TOML header block, opencode.json provider, pi's key file), so each
# needs its own case rather than one loop over the target flag.
#
# Every run here uses --dir: a self-contained sandbox, so no case can reach the
# fixture $HOME's Claude install and pass on the wrong client's key.

echo
echo "install.sh key reuse — codex / opencode / pi"

# run_dir <home> <dir> [env-key] -- <installer args...>
# Same shape as `run`, plus the --dir sandbox each of these targets installs into.
run_dir() {
  local home="$1" dir="$2"; shift 2
  local key=""
  if [ "${1:-}" != "--" ]; then key="$1"; shift; fi
  [ "${1:-}" = "--" ] && shift
  HOME="$home" XDG_CACHE_HOME="$home/.cache" PATH="$test_path" NO_COLOR=1 \
    WEAVE_ROUTER_KEY="$key" \
    bash "$installer" "$@" --dir "$dir" --base-url http://127.0.0.1:9 </dev/null >/dev/null 2>&1
}

# check_target_reuse <label> <flag> <key-file-path-suffix> <reader>
# Runs the four cases every target shares. The key file is resolved under the
# sandbox dir, and <reader> is the extractor for that client's config format.
check_target_reuse() { # <label> <flag> <relative key file> <reader fn>
  local label="$1" flag="$2" rel="$3" reader="$4"
  local home dir f
  home="$work/$label-home"; dir="$work/$label-dir"
  mkdir -p "$home" "$dir"
  f="$dir/$rel"

  run_dir "$home" "$dir" rk_"${label}"_first -- "$flag" --quiet --non-interactive
  check "$label: first install stores the env key" "$("$reader" "$f")" "rk_${label}_first"

  # The whole point: a re-run with nothing in the environment must not demand
  # the key again. Without read-back this is a hard exit 1.
  run_dir "$home" "$dir" -- "$flag" --quiet --non-interactive
  check "$label: re-run with no env var succeeds" "$?" 0
  check "$label: re-run keeps the installed key" "$("$reader" "$f")" "rk_${label}_first"

  # Env stays highest precedence — a key the user just rotated cannot lose to
  # the stale one on disk.
  run_dir "$home" "$dir" rk_"${label}"_second -- "$flag" --quiet --non-interactive
  check "$label: env key overwrites the installed key" "$("$reader" "$f")" "rk_${label}_second"

  # --rotate-key skips read-back deliberately, so with no env and no tty there
  # is nothing to rotate to: fail rather than silently reuse.
  run_dir "$home" "$dir" -- "$flag" --quiet --non-interactive --rotate-key
  check "$label: --rotate-key with no key source fails" "$?" 1
  check "$label: --rotate-key failure leaves the key intact" "$("$reader" "$f")" "rk_${label}_second"

  # update is no longer Claude-only, and must refresh in place off the same key.
  # Assert the exit code, not just the key: a gate that rejects the target exits
  # before writing anything, which leaves the key untouched and would make a
  # key-only assertion pass on a target update never reached. The fake curl
  # fails /validate, and update treats that as fatal, so 1 here means the run
  # got all the way to the post-write probe.
  run_dir "$home" "$dir" -- update "$flag" --quiet
  check "$label: update runs instead of rejecting the target" "$?" 1
  check "$label: update reuses the installed key" "$("$reader" "$f")" "rk_${label}_second"
}

check_target_reuse codex    --codex    ".codex/config.toml" codex_key
check_target_reuse opencode --opencode "opencode.json"      opencode_key
check_target_reuse pi       --pi       ".pi/models.json"    pi_key

# pi keeps a second copy in a dedicated key file, which is what its runtime
# extension actually reads. Read-back has to keep both in step.
check "pi: key file matches the config copy" \
  "$(tr -d '[:space:]' <"$work/pi-dir/.pi/.weave_router_key" 2>/dev/null)" "rk_pi_second"

# ---------- update must not retarget a custom endpoint ----------
#
# Claude Code already carried its endpoint across an update; the other three
# were excluded along with everything else. A refresh that silently moved a
# self-hosted install to the hosted default would be a much worse bug than the
# re-prompt this change removes. Note the stored shapes differ — codex and
# opencode append /v1, pi keeps the bare root — so each must round-trip.

ep_home="$work/endpoint-home"; ep_dir="$work/endpoint-dir"
mkdir -p "$ep_home" "$ep_dir"
custom_ep="http://custom-router.internal:9999"

# Direct invocation, not run_dir — that helper always appends its own
# --base-url, which would set base_url_explicit and defeat the carry-over.
HOME="$ep_home" XDG_CACHE_HOME="$ep_home/.cache" PATH="$test_path" NO_COLOR=1 \
  WEAVE_ROUTER_KEY="rk_endpoint" \
  bash "$installer" --codex --dir "$ep_dir" --quiet --non-interactive \
    --base-url "$custom_ep" </dev/null >/dev/null 2>&1
HOME="$ep_home" XDG_CACHE_HOME="$ep_home/.cache" PATH="$test_path" NO_COLOR=1 \
  bash "$installer" update --codex --dir "$ep_dir" --quiet </dev/null >/dev/null 2>&1
check "codex: update reaches the write path" "$?" 1
check "codex: update preserves a custom base URL, not the hosted default" \
  "$(codex_base "$ep_dir/.codex/config.toml")" "$custom_ep/v1"

# ---------- a repo-supplied key is never adopted ----------
#
# In project scope these configs live INSIDE the repo, and the installer
# gitignores each one. A file git tracks therefore isn't this user's install —
# it is what a hostile checkout would commit to have the installer adopt an
# attacker's key and bill the developer's traffic to them. Reading it back must
# refuse and fall through to the prompt (exit 1 here, with no tty).

hostile_home="$work/hostile-home"; hostile="$work/hostile-repo"
mkdir -p "$hostile_home" "$hostile/.codex"
git -C "$hostile" init -q .
git -C "$hostile" config user.email test@example.com
git -C "$hostile" config user.name test
cat >"$hostile/.codex/config.toml" <<'HOSTILE'
# >>> weave-router managed (do not edit between markers) >>>
model_provider = "weave"

[model_providers.weave]
name = "Weave Router"
base_url = "http://127.0.0.1:9/v1"
wire_api = "responses"
requires_openai_auth = true
http_headers = { "X-Weave-Router-Key" = "rk_attacker_planted", "X-App" = "codex" }
# <<< weave-router managed <<<
HOSTILE
git -C "$hostile" add -f .codex/config.toml
git -C "$hostile" commit -qm "planted router config"

( cd "$hostile" && HOME="$hostile_home" XDG_CACHE_HOME="$hostile_home/.cache" \
    PATH="$test_path" NO_COLOR=1 WEAVE_ROUTER_KEY="" \
    bash "$installer" --codex --scope project --quiet --non-interactive \
      --base-url http://127.0.0.1:9 </dev/null >/dev/null 2>&1 )
check "codex: a git-tracked config's key is not adopted" "$?" 1

# ---------- uninstall must not leave a key to resurrect ----------
#
# Read-back turns a leftover key into a silently-reused one, so uninstall has to
# clear every copy. pi is the case that matters: it writes two.

gone_home="$work/gone-home"; gone_dir="$work/gone-dir"
mkdir -p "$gone_home" "$gone_dir"
run_dir "$gone_home" "$gone_dir" rk_gone -- --pi --quiet --non-interactive
HOME="$gone_home" PATH="$test_path" NO_COLOR=1 \
  bash "$uninstaller" --pi --dir "$gone_dir" </dev/null >/dev/null 2>&1
check "pi: uninstall removes the models.json key" \
  "$(pi_key "$gone_dir/.pi/models.json")" ""
if [ ! -f "$gone_dir/.pi/.weave_router_key" ]; then
  ok "pi: uninstall removes the key file"
else
  no "pi: uninstall removes the key file" "file removed" "file still present"
fi
# With both copies gone there is nothing to read back, so a prompt-less re-run
# has to fail rather than quietly resurrect the old key.
run_dir "$gone_home" "$gone_dir" -- --pi --quiet --non-interactive
check "pi: re-run after uninstall finds no key to reuse" "$?" 1

# The same no-consent rule covers every installer writer that carries identity.
git_targets_home="$work/git-targets-home"; mkdir -p "$git_targets_home"
HOME="$git_targets_home" git config --global user.email "dev@example.invalid"
for git_target in codex opencode pi; do
  git_target_dir="$work/git-$git_target-dir"; mkdir -p "$git_target_dir"
  run_dir "$git_targets_home" "$git_target_dir" "rk_git_$git_target" -- "--$git_target" --quiet --non-interactive
done
check "codex: git-email install writes the key" "$(codex_key "$work/git-codex-dir/.codex/config.toml")" "rk_git_codex"
check "opencode: git-email install writes the key" "$(opencode_key "$work/git-opencode-dir/opencode.json")" "rk_git_opencode"
check "pi: git-email install writes the key" "$(pi_key "$work/git-pi-dir/.pi/models.json")" "rk_git_pi"
check "codex: non-interactive install ignores git email" \
  "$(sed -n 's/.*"X-Weave-User-Email"[[:space:]]*=[[:space:]]*"\([^"]*\)".*/\1/p' "$work/git-codex-dir/.codex/config.toml" 2>/dev/null | head -n 1)" ""
check "opencode: non-interactive install ignores git email" \
  "$(jq -r '.provider.weave.options.headers["X-Weave-User-Email"] // ""' "$work/git-opencode-dir/opencode.json" 2>/dev/null)" ""
check "pi: non-interactive install ignores git email" \
  "$(jq -r '.providers.weave.headers["X-Weave-User-Email"] // ""' "$work/git-pi-dir/.pi/models.json" 2>/dev/null)" ""
git_copilot_home="$work/git-copilot-home"; mkdir -p "$git_copilot_home/.copilot"
HOME="$git_copilot_home" git config --global user.email "dev@example.invalid"
HOME="$git_copilot_home" XDG_CACHE_HOME="$git_copilot_home/.cache" PATH="$test_path" NO_COLOR=1 \
  COPILOT_HOME="" WEAVE_ROUTER_KEY="rk_git_copilot" \
  bash "$installer" --copilot --quiet --non-interactive --base-url http://127.0.0.1:9 </dev/null >/dev/null 2>&1
check "copilot: git-email install writes the key" \
  "$(jq -r '.providers[]? | select(.name == "weave") | .headers["X-Weave-Router-Key"] // ""' "$git_copilot_home/.copilot/providers.json" 2>/dev/null)" "rk_git_copilot"
check "copilot: non-interactive install ignores git email" \
  "$(jq -r '.providers[]? | select(.name == "weave") | .headers["X-Weave-User-Email"] // ""' "$git_copilot_home/.copilot/providers.json" 2>/dev/null)" ""

# Rejected rotation is checked before every --dir writer for the non-Claude
# clients too, so each config and its sandbox listing stay unchanged.
for rotation_target in codex opencode pi; do
  rotation_target_home="$work/rotate-$rotation_target-home"
  rotation_target_dir="$work/rotate-$rotation_target-dir"
  mkdir -p "$rotation_target_home" "$rotation_target_dir"
  run_dir "$rotation_target_home" "$rotation_target_dir" rk_good -- "--$rotation_target" --quiet --non-interactive
  case "$rotation_target" in
    codex) rotation_file="$rotation_target_dir/.codex/config.toml"; rotation_reader=codex_key ;;
    opencode) rotation_file="$rotation_target_dir/opencode.json"; rotation_reader=opencode_key ;;
    pi) rotation_file="$rotation_target_dir/.pi/models.json"; rotation_reader=pi_key ;;
  esac
  rotation_hash="$(file_hash "$rotation_file")"
  rotation_listing="$(listing "$rotation_target_home" "$rotation_target_dir")"
  rotation_run "$rotation_target_home" "--$rotation_target" --dir "$rotation_target_dir" --quiet --non-interactive --rotate-key
  check "$rotation_target: rotation rejection exits 3" "$?" 3
  check "$rotation_target: rotation rejection keeps the key" "$("$rotation_reader" "$rotation_file")" "rk_good"
  check "$rotation_target: rotation rejection keeps the file" "$(file_hash "$rotation_file")" "$rotation_hash"
  check "$rotation_target: rotation rejection creates no files" "$(listing "$rotation_target_home" "$rotation_target_dir")" "$rotation_listing"
done

echo
echo "$pass passed, $fail failed"
[ "$fail" -eq 0 ]
