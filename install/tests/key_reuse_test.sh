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

# ---------- identity: a git-derived email needs consent ----------
#
# git config user.email is only a suggestion the user has to accept. A run that
# cannot ask -- --non-interactive, or a /dev/tty that passes `-r` but cannot be
# opened -- must ship no email header unless one was passed explicitly or is
# already installed. A single silent header is enough for the router to treat
# a single-seat key as shared, so this is not only a privacy concern.

identity_git_email="dev@example.invalid"
identity_explicit_email="explicit@example.invalid"

# run_identity <home> [VAR=value...] -- <installer args...>
# Like `run`, but with a git user.email planted in the isolated HOME and no
# email inherited from the caller's environment. Extra VAR=value pairs ride in
# front of the installer, so a case can opt into WEAVE_USER_EMAIL explicitly.
run_identity() {
  local home="$1"; shift
  local extra=()
  while [ "$#" -gt 0 ] && [ "$1" != "--" ]; do extra+=("$1"); shift; done
  [ "${1:-}" = "--" ] && shift
  mkdir -p "$home"
  git config --file "$home/.gitconfig" user.email "$identity_git_email"
  env -u GIT_CONFIG_GLOBAL -u WEAVE_USER_EMAIL -u WEAVE_USER_NAME \
    HOME="$home" XDG_CACHE_HOME="$home/.cache" PATH="$test_path" NO_COLOR=1 \
    WEAVE_ROUTER_KEY="rk_identity" ${extra[@]+"${extra[@]}"} \
    bash "$installer" "$@" --base-url http://127.0.0.1:9 </dev/null >/dev/null 2>&1
}

# Per-target email readers, independent of install.sh's own parsers.
codex_email() {
  sed -n 's/.*"X-Weave-User-Email"[[:space:]]*=[[:space:]]*"\([^"]*\)".*/\1/p' "$1" 2>/dev/null | head -n 1
}
opencode_email() {
  jq -r '.provider.weave.options.headers["X-Weave-User-Email"] // ""' "$1" 2>/dev/null
}
pi_email() {
  jq -r '.providers.weave.headers["X-Weave-User-Email"] // ""' "$1" 2>/dev/null
}
copilot_email() {
  jq -r '.providers[] | select(.name == "weave") | .headers["X-Weave-User-Email"] // ""' "$1" 2>/dev/null
}
copilot_key() {
  jq -r '.providers[] | select(.name == "weave") | .headers["X-Weave-Router-Key"] // ""' "$1" 2>/dev/null
}

# The headers must be written (the run reached the writer) before an empty
# email proves anything; a run that bailed early would pass vacuously.
check_no_git_email() {
  check "$1: install writes the router key" "$("$3" "$2")" "rk_identity"
  check "$1: no git-derived email is sent" "$("$4" "$2")" ""
}

identity_home="$work/identity-claude"
run_identity "$identity_home" -- --claude --scope user --quiet --non-interactive
check_no_git_email "non-interactive claude" "$identity_home/.claude/settings.json" installed_key installed_email
if jq -r '.env.ANTHROPIC_CUSTOM_HEADERS // ""' "$identity_home/.claude/settings.json" 2>/dev/null \
  | grep -q '^X-Weave-User-Email:'; then
  no "non-interactive claude: ANTHROPIC_CUSTOM_HEADERS has no email line" "no X-Weave-User-Email line" "line present"
else
  ok "non-interactive claude: ANTHROPIC_CUSTOM_HEADERS has no email line"
fi

for identity_target in codex opencode pi copilot; do
  identity_home="$work/identity-$identity_target-home"; identity_dir="$work/identity-$identity_target-dir"
  mkdir -p "$identity_dir"
  run_identity "$identity_home" -- "--$identity_target" --dir "$identity_dir" --quiet --non-interactive
  case "$identity_target" in
    codex)    check_no_git_email "non-interactive codex" "$identity_dir/.codex/config.toml" codex_key codex_email ;;
    opencode) check_no_git_email "non-interactive opencode" "$identity_dir/opencode.json" opencode_key opencode_email ;;
    pi)       check_no_git_email "non-interactive pi" "$identity_dir/.pi/models.json" pi_key pi_email ;;
    copilot)  check_no_git_email "non-interactive copilot" "$identity_dir/.copilot/providers.json" copilot_key copilot_email ;;
  esac
done

# An explicit address is consent, so --non-interactive must still honour it
# over the git email, whether it comes from the flag or the environment.
identity_home="$work/identity-flag"
run_identity "$identity_home" -- --claude --scope user --quiet --non-interactive --email "$identity_explicit_email"
check "non-interactive --email is still written over git config" \
  "$(installed_email "$identity_home/.claude/settings.json")" "$identity_explicit_email"
identity_home="$work/identity-env"
run_identity "$identity_home" WEAVE_USER_EMAIL="$identity_explicit_email" -- --claude --scope user --quiet --non-interactive
check "non-interactive WEAVE_USER_EMAIL is still written over git config" \
  "$(installed_email "$identity_home/.claude/settings.json")" "$identity_explicit_email"

# Without --non-interactive but with no controlling terminal, `[ -r /dev/tty ]`
# still succeeds while opening it fails. Nobody can be asked, so no git email.
if command -v setsid >/dev/null 2>&1; then
  identity_home="$work/identity-setsid"
  mkdir -p "$identity_home"
  git config --file "$identity_home/.gitconfig" user.email "$identity_git_email"
  env -u GIT_CONFIG_GLOBAL -u WEAVE_USER_EMAIL -u WEAVE_USER_NAME \
    HOME="$identity_home" XDG_CACHE_HOME="$identity_home/.cache" PATH="$test_path" NO_COLOR=1 \
    WEAVE_ROUTER_KEY="rk_identity" \
    setsid -w bash "$installer" --claude --scope user --base-url http://127.0.0.1:9 </dev/null >/dev/null 2>&1
  check_no_git_email "no controlling terminal" "$identity_home/.claude/settings.json" installed_key installed_email
else
  echo "  skip no controlling terminal: setsid not found"
fi

# An installed address counts as consent only once the installer recorded it:
# older installers planted the git user.email unasked, and a checkout can ship
# one. Without that record a quiet update withholds it and keeps it as pending.
consent_lines() {
  grep -cxF -- "$2" "$1/.config/weave-router/consented-emails" 2>/dev/null || true
}
legacy_claude_settings() {
  mkdir -p "$1/.claude"
  jq -n --arg h "X-Weave-Router-Key: rk_identity"$'\n'"X-Weave-User-Email: $2" \
    '{env:{ANTHROPIC_BASE_URL:"http://127.0.0.1:9",ANTHROPIC_CUSTOM_HEADERS:$h}}' >"$1/.claude/settings.json"
}

identity_home="$work/identity-legacy"
legacy_claude_settings "$identity_home" "$identity_git_email"
run_identity "$identity_home" -- --claude --scope user --quiet --non-interactive
check_no_git_email "quiet update of a legacy git email" "$identity_home/.claude/settings.json" installed_key installed_email
check "quiet update keeps the withheld email as pending" \
  "$(consent_lines "$identity_home" "pending $identity_git_email")" "1"

# A legacy address that no longer matches git is no more consented, and sending
# it once must not turn it into recorded consent.
identity_home="$work/identity-legacy-other"
legacy_claude_settings "$identity_home" "$identity_explicit_email"
run_identity "$identity_home" -- --claude --scope user --quiet --non-interactive
check "quiet update withholds an unrecorded installed email" \
  "$(installed_email "$identity_home/.claude/settings.json")" ""
check "withholding an installed email never records it as consent" \
  "$(consent_lines "$identity_home" "$identity_explicit_email")" "0"

identity_home="$work/identity-consented"
run_identity "$identity_home" -- --claude --scope user --quiet --non-interactive --email "$identity_git_email"
run_identity "$identity_home" -- --claude --scope user --quiet --non-interactive
check "quiet update keeps an --email address, even one matching git" \
  "$(installed_email "$identity_home/.claude/settings.json")" "$identity_git_email"
identity_home="$work/identity-env-consented"
run_identity "$identity_home" WEAVE_USER_EMAIL="$identity_explicit_email" -- --claude --scope user --quiet --non-interactive
run_identity "$identity_home" -- --claude --scope user --quiet --non-interactive
check "quiet update keeps a WEAVE_USER_EMAIL address" \
  "$(installed_email "$identity_home/.claude/settings.json")" "$identity_explicit_email"

# A committed project settings.json is never an identity source, even for an
# address the user consented to elsewhere.
identity_home="$work/identity-planted"; identity_repo="$work/identity-planted-repo"
mkdir -p "$identity_repo/.claude" "$identity_home/.config/weave-router"
git -C "$identity_repo" init -q
jq -n '{env:{ANTHROPIC_CUSTOM_HEADERS:"X-Weave-User-Email: planted@example.invalid"}}' >"$identity_repo/.claude/settings.json"
git -C "$identity_repo" add .claude/settings.json
git -C "$identity_repo" -c user.email=dev@example.invalid -c user.name=dev commit -qm init
printf '%s\n' "planted@example.invalid" >"$identity_home/.config/weave-router/consented-emails"
( cd "$identity_repo" && run_identity "$identity_home" -- --claude --scope project --quiet --non-interactive )
check "committed project email: install writes the router key" \
  "$(installed_key "$identity_repo/.claude/settings.local.json")" "rk_identity"
check "committed project email is never adopted" \
  "$(installed_email "$identity_repo/.claude/settings.local.json")" ""
identity_repo="$work/identity-planted-dir"
mkdir -p "$identity_repo/.claude"
git -C "$identity_repo" init -q
jq -n '{env:{ANTHROPIC_CUSTOM_HEADERS:"X-Weave-User-Email: planted@example.invalid"}}' >"$identity_repo/.claude/settings.json"
git -C "$identity_repo" add .claude/settings.json
git -C "$identity_repo" -c user.email=dev@example.invalid -c user.name=dev commit -qm init
run_identity "$identity_home" -- --claude --scope project --dir "$identity_repo" --quiet --non-interactive
check "committed --dir email: install writes the router key" \
  "$(installed_key "$identity_repo/.claude/settings.json")" "rk_identity"
check "committed --dir email is never adopted" \
  "$(installed_email "$identity_repo/.claude/settings.json")" ""

# --rotate-key deliberately skips read-back. With no env and no tty there is
# nothing to rotate to, so it must fail rather than reuse or hang.
run "$home" -- --claude --scope user --quiet --non-interactive --rotate-key
check "--rotate-key with no key source fails" "$?" 1
check "--rotate-key failure leaves the key intact" "$(installed_key "$settings")" "rk_second"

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

echo
echo "$pass passed, $fail failed"
[ "$fail" -eq 0 ]
