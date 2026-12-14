#!/usr/bin/env bash
#
# Offline regression tests for direct-client beta access: the claude-beta
# launcher and weave-beta.json, `beta on|off|status`, the Codex weave-beta
# profile, the status-line BETA badge, and their removal on uninstall.

set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
installer="${INSTALLER:-$script_dir/../install.sh}"
uninstaller="${UNINSTALLER:-$script_dir/../uninstall.sh}"
statusline="$script_dir/../cc-statusline.sh"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/bin"
printf '%s\n' '#!/usr/bin/env bash' 'exit 22' >"$work/bin/curl"
printf '%s\n' '#!/usr/bin/env bash' 'exit 0' >"$work/bin/claude"
printf '%s\n' '#!/usr/bin/env bash' 'exit 0' >"$work/bin/codex"
chmod +x "$work/bin/curl" "$work/bin/claude" "$work/bin/codex"

hosted="https://router.weaveos.com"
beta_default="https://beta.router.workweave.ai"

fail() { echo "FAIL: $*" >&2; exit 1; }

install_for() { # install_for <home> <target> [args...]
  local home="$1" target="$2"
  shift 2
  HOME="$home" XDG_CACHE_HOME="$home/.cache" PATH="$work/bin:$PATH" ANTHROPIC_MODEL="" \
    NO_COLOR=1 WEAVE_ROUTER_KEY=rk_beta_test \
    bash "$installer" "--$target" --quiet --non-interactive --scope user "$@" </dev/null >"$work/output" 2>&1 \
    || { cat "$work/output" >&2; fail "install --$target $*"; }
}
router() { # router <home> <args...>
  local home="$1"
  shift
  HOME="$home" XDG_CACHE_HOME="$home/.cache" PATH="$work/bin:$PATH" NO_COLOR=1 \
    bash "$installer" "$@" </dev/null >"$work/output" 2>&1
}
uninstall_for() {
  local home="$1" target="$2"
  HOME="$home" PATH="$work/bin:$PATH" NO_COLOR=1 bash "$uninstaller" "--$target" --scope user </dev/null >"$work/output" 2>&1 \
    || { cat "$work/output" >&2; fail "uninstall --$target"; }
}

# --- Claude Code: hosted install writes the beta settings and launcher. ---
claude_home="$work/claude"
mkdir -p "$claude_home"
install_for "$claude_home" claude --base-url "$hosted"
settings="$claude_home/.claude/settings.json"
beta_file="$claude_home/.claude/weave-beta.json"
launcher="$claude_home/.weave/bin/claude-beta"
[ -f "$beta_file" ] || fail "weave-beta.json was not written"
[ "$(jq -r '.env.ANTHROPIC_BASE_URL' "$beta_file")" = "$beta_default" ] || fail "beta settings do not point at the beta host"
[ "$(jq -r '.env.ANTHROPIC_CUSTOM_HEADERS' "$beta_file")" = "$(jq -r '.env.ANTHROPIC_CUSTOM_HEADERS' "$settings")" ] \
  || fail "beta settings do not carry the same router key headers"
[ "$(jq -r '.env | has("WEAVE_ROUTER_BETA_URL")' "$beta_file")" = false ] || fail "default beta host was written as an override"
[ "$(stat -c %a "$beta_file" 2>/dev/null || stat -f %Lp "$beta_file")" = 600 ] || fail "weave-beta.json is not mode 600"
[ "$(jq -r '.env.ANTHROPIC_BASE_URL' "$settings")" = "$hosted" ] || fail "stable settings were changed"
[ -x "$launcher" ] || fail "claude-beta launcher was not installed"
grep -Fq -- "--settings" "$launcher" || fail "claude-beta does not pass --settings"
grep -Fq "$beta_file" "$launcher" || fail "claude-beta does not point at weave-beta.json"

# The launcher runs claude with the beta settings and forwards arguments.
# shellcheck disable=SC2016 # the stub expands these when it runs
printf '%s\n' '#!/usr/bin/env bash' 'printf "%s\n" "$@" >"$CLAUDE_ARGS_OUT"' >"$work/bin/claude"
CLAUDE_ARGS_OUT="$work/claude-args" PATH="$work/bin:$PATH" "$launcher" --resume abc
[ "$(cat "$work/claude-args")" = "$(printf '%s\n' --settings "$beta_file" --resume abc)" ] || fail "claude-beta argv: $(cat "$work/claude-args")"
printf '%s\n' '#!/usr/bin/env bash' 'exit 0' >"$work/bin/claude"

# The PATH hint checks the caller's PATH, not the one the installer extends
# with ~/.weave/bin for its own use, so a new launcher dir is always named.
hint_home="$work/path-hint"
mkdir -p "$hint_home"
HOME="$hint_home" XDG_CACHE_HOME="$hint_home/.cache" PATH="$work/bin:$PATH" ANTHROPIC_MODEL="" NO_COLOR=1 WEAVE_ROUTER_KEY=rk_beta_test \
  bash "$installer" --claude --non-interactive --scope user --base-url "$hosted" </dev/null >"$work/output" 2>&1 \
  || { cat "$work/output" >&2; fail "non-quiet install"; }
grep -Fq "Add $hint_home/.weave/bin to your PATH" "$work/output" || fail "install did not print the PATH hint for claude-beta: $(cat "$work/output")"
HOME="$hint_home" XDG_CACHE_HOME="$hint_home/.cache" PATH="$work/bin:$hint_home/.weave/bin:$PATH" ANTHROPIC_MODEL="" NO_COLOR=1 WEAVE_ROUTER_KEY=rk_beta_test \
  bash "$installer" --claude --non-interactive --scope user --base-url "$hosted" </dev/null >"$work/output" 2>&1 \
  || { cat "$work/output" >&2; fail "non-quiet reinstall"; }
if grep -Fq "to your PATH to run claude-beta" "$work/output"; then fail "PATH hint printed although the launcher dir is on PATH"; fi

# A user-owned file at the launcher path is left alone on reinstall.
user_home="$work/user-launcher"
mkdir -p "$user_home/.weave/bin"
printf '%s\n' '#!/usr/bin/env bash' 'echo mine' >"$user_home/.weave/bin/claude-beta"
install_for "$user_home" claude --base-url "$hosted"
[ "$(sed -n 2p "$user_home/.weave/bin/claude-beta")" = "echo mine" ] || fail "installer overwrote a user-owned claude-beta"

# A --dir install refuses a symlinked launcher directory.
dir_home="$work/dir-install"
mkdir -p "$dir_home/tree/.weave" "$work/elsewhere"
ln -s "$work/elsewhere" "$dir_home/tree/.weave/bin"
if HOME="$dir_home" XDG_CACHE_HOME="$dir_home/.cache" PATH="$work/bin:$PATH" NO_COLOR=1 WEAVE_ROUTER_KEY=rk_beta_test \
  bash "$installer" --claude --quiet --non-interactive --dir "$dir_home/tree" --base-url "$hosted" </dev/null >"$work/output" 2>&1; then
  fail "--dir install wrote through a symlinked .weave/bin"
fi
[ ! -e "$work/elsewhere/claude-beta" ] || fail "--dir install wrote the launcher through a symlink"

# --- beta on / status / off rewrites only the base URL. ---
router "$claude_home" beta status || fail "beta status failed"
grep -q 'stable' "$work/output" || fail "beta status did not report stable: $(cat "$work/output")"
router "$claude_home" beta on || fail "beta on failed"
grep -q 'Restart Claude Code' "$work/output" || fail "beta on did not ask for a restart"
[ "$(jq -r '.env.ANTHROPIC_BASE_URL' "$settings")" = "$beta_default" ] || fail "beta on did not move the base URL"
[ "$(jq -r '.env.ANTHROPIC_CUSTOM_HEADERS' "$settings")" = "$(jq -r '.env.ANTHROPIC_CUSTOM_HEADERS' "$beta_file")" ] \
  || fail "beta on changed the router key"
router "$claude_home" beta status || fail "beta status failed"
grep -q 'beta' "$work/output" || fail "beta status did not report beta"
router "$claude_home" beta on || fail "repeat beta on failed"
grep -q 'already on beta' "$work/output" || fail "repeat beta on was not a no-op"
# `update` keeps the beta endpoint and still writes beta settings for it.
# Offline, update cannot verify the key and exits non-zero; the files it
# rewrote before that check are what matter here.
router "$claude_home" update --claude --quiet --scope user || true
[ "$(jq -r '.env.ANTHROPIC_BASE_URL' "$settings")" = "$beta_default" ] || fail "update dropped the beta switch"
[ "$(jq -r '.env.ANTHROPIC_BASE_URL' "$beta_file")" = "$beta_default" ] || fail "update rewrote beta settings off the beta host"
router "$claude_home" beta off || fail "beta off failed"
[ "$(jq -r '.env.ANTHROPIC_BASE_URL' "$settings")" = "$hosted" ] || fail "beta off did not restore the stable URL"
[ ! -e "$claude_home/.claude/.weave-beta-switch.json" ] || fail "beta off left its sidecar"
if router "$claude_home" beta --codex on; then fail "beta accepted --codex"; fi
router "$claude_home" beta --status || fail "beta --status failed"
grep -q 'Claude Code: stable' "$work/output" || fail "beta --status did not report the channel: $(cat "$work/output")"
if router "$claude_home" beta sideways; then fail "beta accepted an unknown action"; fi

# beta on refuses while the router is off.
router "$claude_home" off --claude || fail "off failed"
router "$claude_home" beta on || true
grep -q "isn't routed" "$work/output" || fail "beta on while off did not refuse"
router "$claude_home" on --claude || fail "on failed"
# beta off while the router is off keeps the sidecar that restores stable.
router "$claude_home" beta on || fail "beta on failed"
router "$claude_home" off --claude || fail "off failed"
router "$claude_home" beta off || true
[ -e "$claude_home/.claude/.weave-beta-switch.json" ] || fail "beta off while off dropped its sidecar"
router "$claude_home" on --claude || fail "on failed"
router "$claude_home" beta off || fail "beta off failed"
[ "$(jq -r '.env.ANTHROPIC_BASE_URL' "$settings")" = "$hosted" ] || fail "beta off after on did not restore stable"
# beta off writes back only a stable URL the installer would have recorded. A
# tampered sidecar must not send the router key to another host.
for tampered in "https://router.example.net" "https://user:secret@router.weaveos.com" \
    "http://router.weaveos.com" "$beta_default" "https://router.weaveos.com/v1?x=1" \
    "$(printf 'https://router.weaveos.com\nhttps://router.example.net')"; do
  router "$claude_home" beta on || fail "beta on failed"
  jq -n --arg url "$tampered" --arg beta "$beta_default" '{stable_base_url: $url, beta_base_url: $beta}' \
    >"$claude_home/.claude/.weave-beta-switch.json"
  router "$claude_home" beta off || true
  [ "$(jq -r '.env.ANTHROPIC_BASE_URL' "$settings")" = "$beta_default" ] || fail "beta off wrote a tampered stable URL: $tampered"
  grep -q 'not one the installer writes' "$work/output" || fail "beta off did not explain the refused stable URL: $(cat "$work/output")"
  printf '{"stable_base_url":"%s"}\n' "$hosted" >"$claude_home/.claude/.weave-beta-switch.json"
  router "$claude_home" beta off || fail "beta off failed"
  [ "$(jq -r '.env.ANTHROPIC_BASE_URL' "$settings")" = "$hosted" ] || fail "beta off did not restore stable after a refused sidecar"
done

# --- Self-hosted: no beta unless WEAVE_ROUTER_BETA_URL names one. ---
selfhosted_home="$work/selfhosted"
mkdir -p "$selfhosted_home"
install_for "$selfhosted_home" claude --base-url http://127.0.0.1:9
[ ! -e "$selfhosted_home/.claude/weave-beta.json" ] || fail "self-hosted install wrote beta settings without a beta host"
[ ! -e "$selfhosted_home/.weave/bin/claude-beta" ] || fail "self-hosted install wrote a launcher without a beta host"
router "$selfhosted_home" beta on || true
grep -q 'no beta channel' "$work/output" || fail "beta on without a beta host did not explain"
WEAVE_ROUTER_BETA_URL=http://127.0.0.2:9 install_for "$selfhosted_home" claude --base-url http://127.0.0.1:9
[ "$(jq -r '.env.ANTHROPIC_BASE_URL' "$selfhosted_home/.claude/weave-beta.json")" = http://127.0.0.2:9 ] || fail "WEAVE_ROUTER_BETA_URL was not used"
[ "$(jq -r '.env.WEAVE_ROUTER_BETA_URL' "$selfhosted_home/.claude/weave-beta.json")" = http://127.0.0.2:9 ] || fail "beta override not carried for the status line"
# beta on|off find the saved self-hosted beta endpoint without the env var,
# and beta off restores the stable URL instead of claiming it is stable.
selfhosted_settings="$selfhosted_home/.claude/settings.json"
router "$selfhosted_home" beta on || fail "self-hosted beta on failed"
[ "$(jq -r '.env.ANTHROPIC_BASE_URL' "$selfhosted_settings")" = http://127.0.0.2:9 ] || fail "self-hosted beta on did not use the saved beta host"
router "$selfhosted_home" beta off || fail "self-hosted beta off failed"
[ "$(jq -r '.env.ANTHROPIC_BASE_URL' "$selfhosted_settings")" = http://127.0.0.1:9 ] || fail "self-hosted beta off did not restore stable: $(cat "$work/output")"
# For a self-hosted beta host, beta on also names it for the status line's
# BETA badge, and beta off puts back the value it replaced.
router "$selfhosted_home" beta on || fail "self-hosted beta on failed"
[ "$(jq -r '.env.WEAVE_ROUTER_BETA_URL' "$selfhosted_settings")" = http://127.0.0.2:9 ] || fail "self-hosted beta on did not set the status line beta host"
out="$(printf '%s' '{"session_id":"s1","model":{"id":"claude-opus-5"}}' \
  | env HOME="$selfhosted_home" XDG_CACHE_HOME="$selfhosted_home/.cache" WEAVE_DISPLAY_SETTINGS_COLD_WAIT_TENTHS=0 PATH="$work/bin:$PATH" \
    ANTHROPIC_BASE_URL="$(jq -r '.env.ANTHROPIC_BASE_URL' "$selfhosted_settings")" WEAVE_ROUTER_BETA_URL="$(jq -r '.env.WEAVE_ROUTER_BETA_URL' "$selfhosted_settings")" \
    bash "$statusline" 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g')"
case "$out" in *BETA*) ;; *) fail "self-hosted beta on leaves the status line without BETA: $out" ;; esac
router "$selfhosted_home" beta off || fail "self-hosted beta off failed"
[ "$(jq -r '.env | has("WEAVE_ROUTER_BETA_URL")' "$selfhosted_settings")" = false ] || fail "beta off left the status line beta host"
jq '.env.WEAVE_ROUTER_BETA_URL = "http://127.0.0.4:9"' "$selfhosted_settings" >"$work/settings.tmp" && mv "$work/settings.tmp" "$selfhosted_settings"
router "$selfhosted_home" beta on || fail "self-hosted beta on failed"
router "$selfhosted_home" beta off || fail "self-hosted beta off failed"
[ "$(jq -r '.env.WEAVE_ROUTER_BETA_URL' "$selfhosted_settings")" = http://127.0.0.4:9 ] || fail "beta off did not restore the earlier WEAVE_ROUTER_BETA_URL"
jq '.env |= del(.WEAVE_ROUTER_BETA_URL)' "$selfhosted_settings" >"$work/settings.tmp" && mv "$work/settings.tmp" "$selfhosted_settings"
# A tampered sidecar cannot move a self-hosted key to a plain-http remote host.
router "$selfhosted_home" beta on || fail "self-hosted beta on failed"
jq '.stable_base_url = "http://router.example.net:9"' "$selfhosted_home/.claude/.weave-beta-switch.json" >"$work/switch.tmp" \
  && mv "$work/switch.tmp" "$selfhosted_home/.claude/.weave-beta-switch.json"
router "$selfhosted_home" beta off || true
[ "$(jq -r '.env.ANTHROPIC_BASE_URL' "$selfhosted_settings")" = http://127.0.0.2:9 ] || fail "self-hosted beta off wrote a tampered stable URL"
jq '.stable_base_url = "http://127.0.0.1:9"' "$selfhosted_home/.claude/.weave-beta-switch.json" >"$work/switch.tmp" \
  && mv "$work/switch.tmp" "$selfhosted_home/.claude/.weave-beta-switch.json"
router "$selfhosted_home" beta off || fail "self-hosted beta off failed"
[ "$(jq -r '.env.ANTHROPIC_BASE_URL' "$selfhosted_settings")" = http://127.0.0.1:9 ] || fail "self-hosted beta off did not restore stable"
# update with a replacement key keeps the saved self-hosted beta endpoint and
# rewrites weave-beta.json with the new key.
HOME="$selfhosted_home" XDG_CACHE_HOME="$selfhosted_home/.cache" PATH="$work/bin:$PATH" NO_COLOR=1 WEAVE_ROUTER_KEY=rk_beta_replacement \
  bash "$installer" update --claude --quiet --scope user </dev/null >"$work/output" 2>&1 || true
grep -q 'rk_beta_replacement' "$selfhosted_settings" || fail "update did not write the replacement key: $(cat "$work/output")"
[ -f "$selfhosted_home/.claude/weave-beta.json" ] || fail "update with a replacement key deleted the self-hosted beta settings"
[ "$(jq -r '.env.ANTHROPIC_BASE_URL' "$selfhosted_home/.claude/weave-beta.json")" = http://127.0.0.2:9 ] || fail "update with a replacement key lost the self-hosted beta endpoint"
[ "$(jq -r '.env.ANTHROPIC_CUSTOM_HEADERS' "$selfhosted_home/.claude/weave-beta.json")" = "$(jq -r '.env.ANTHROPIC_CUSTOM_HEADERS' "$selfhosted_settings")" ] \
  || fail "update with a replacement key left the old key in weave-beta.json"
[ -x "$selfhosted_home/.weave/bin/claude-beta" ] || fail "update with a replacement key deleted claude-beta"
# Without the saved stable URL, beta off never falls back to the hosted router.
router "$selfhosted_home" beta on || fail "self-hosted beta on failed"
rm -f "$selfhosted_home/.claude/.weave-beta-switch.json"
router "$selfhosted_home" beta off || true
[ "$(jq -r '.env.ANTHROPIC_BASE_URL' "$selfhosted_settings")" = http://127.0.0.2:9 ] || fail "beta off guessed a stable endpoint for a self-hosted install"
grep -q 'stable endpoint is missing' "$work/output" || fail "beta off without the sidecar did not explain"
# A sidecar left from a hosted `beta on` never picks the beta host after the
# install moves to a self-hosted router.
printf '{"stable_base_url":"%s"}\n' "$hosted" >"$selfhosted_home/.claude/.weave-beta-switch.json"
jq '.env.ANTHROPIC_BASE_URL = "http://127.0.0.1:9"' "$selfhosted_settings" >"$work/settings.tmp" && mv "$work/settings.tmp" "$selfhosted_settings"
rm -f "$selfhosted_home/.claude/weave-beta.json"
router "$selfhosted_home" beta on || true
[ "$(jq -r '.env.ANTHROPIC_BASE_URL' "$selfhosted_settings")" = http://127.0.0.1:9 ] || fail "beta on took the beta host from a stale sidecar"
rm -f "$selfhosted_home/.claude/.weave-beta-switch.json"
# A beta host named only for `beta on` is recorded, so a later beta off (or
# status) without the variable still finds it and restores stable.
envonly_home="$work/envonly"
mkdir -p "$envonly_home"
install_for "$envonly_home" claude --base-url http://127.0.0.1:9
envonly_settings="$envonly_home/.claude/settings.json"
WEAVE_ROUTER_BETA_URL=http://127.0.0.5:9 router "$envonly_home" beta on || fail "env-only beta on failed"
[ "$(jq -r '.env.ANTHROPIC_BASE_URL' "$envonly_settings")" = http://127.0.0.5:9 ] || fail "env-only beta on did not use WEAVE_ROUTER_BETA_URL"
router "$envonly_home" beta status || fail "beta status failed"
grep -q 'Claude Code: beta' "$work/output" || fail "beta status without the variable did not report beta: $(cat "$work/output")"
router "$envonly_home" update --claude --quiet --scope user || true
[ -e "$envonly_home/.claude/.weave-beta-switch.json" ] || fail "update dropped the sidecar of an env-only beta on"
router "$envonly_home" beta off || fail "env-only beta off failed"
[ "$(jq -r '.env.ANTHROPIC_BASE_URL' "$envonly_settings")" = http://127.0.0.1:9 ] || fail "beta off without the variable left beta active: $(cat "$work/output")"
[ "$(jq -r '.env | has("WEAVE_ROUTER_BETA_URL")' "$envonly_settings")" = false ] || fail "env-only beta off left the status line beta host"
# beta on refuses a stable endpoint beta off could not put back.
jq '.env.ANTHROPIC_BASE_URL = "http://router.example.net:9"' "$envonly_settings" >"$work/settings.tmp" && mv "$work/settings.tmp" "$envonly_settings"
WEAVE_ROUTER_BETA_URL=http://127.0.0.5:9 router "$envonly_home" beta on || true
[ "$(jq -r '.env.ANTHROPIC_BASE_URL' "$envonly_settings")" = http://router.example.net:9 ] || fail "beta on switched away from a stable URL beta off cannot restore"
# Uninstall while on a self-hosted beta host removes the status line override.
jq '.env.ANTHROPIC_BASE_URL = "http://127.0.0.1:9"' "$envonly_settings" >"$work/settings.tmp" && mv "$work/settings.tmp" "$envonly_settings"
WEAVE_ROUTER_BETA_URL=http://127.0.0.5:9 router "$envonly_home" beta on || fail "env-only beta on failed"
uninstall_for "$envonly_home" claude
[ "$(jq -r '(.env // {}) | has("WEAVE_ROUTER_BETA_URL")' "$envonly_settings")" = false ] || fail "uninstall left the beta on status line override"

# Retargeting to a router with no beta channel removes the old beta files.
install_for "$selfhosted_home" claude --base-url http://127.0.0.1:9
[ ! -e "$selfhosted_home/.claude/weave-beta.json" ] || fail "retarget kept weave-beta.json for the old beta host"
[ ! -e "$selfhosted_home/.weave/bin/claude-beta" ] || fail "retarget kept the claude-beta launcher"
printf '{"env":{"ANTHROPIC_BASE_URL":"http://127.0.0.3:9"},"model":"mine"}\n' >"$selfhosted_home/.claude/weave-beta.json"
install_for "$selfhosted_home" claude --base-url http://127.0.0.1:9
[ "$(jq -r '.model' "$selfhosted_home/.claude/weave-beta.json")" = mine ] || fail "install removed a user-owned weave-beta.json"
# A beta override in a file the installer did not write is never used.
printf '{"env":{"WEAVE_ROUTER_BETA_URL":"http://127.0.0.3:9"},"model":"mine"}\n' >"$selfhosted_home/.claude/weave-beta.json"
router "$selfhosted_home" beta on || true
[ "$(jq -r '.env.ANTHROPIC_BASE_URL' "$selfhosted_settings")" = http://127.0.0.1:9 ] || fail "beta on used the override from a user-owned weave-beta.json"
uninstall_for "$selfhosted_home" claude
[ -e "$selfhosted_home/.claude/weave-beta.json" ] || fail "uninstall removed a user-owned weave-beta.json"

# Project scope never writes personal beta assets.
project_home="$work/project"
mkdir -p "$project_home/repo"
git -C "$project_home/repo" init -q
( cd "$project_home/repo" && HOME="$project_home" XDG_CACHE_HOME="$project_home/.cache" PATH="$work/bin:$PATH" NO_COLOR=1 WEAVE_ROUTER_KEY=rk_beta_test \
  bash "$installer" --claude --quiet --non-interactive --scope project --base-url "$hosted" </dev/null >"$work/output" 2>&1 ) \
  || { cat "$work/output" >&2; fail "project install"; }
[ ! -e "$project_home/repo/.claude/weave-beta.json" ] || fail "project install wrote weave-beta.json"

# --- Uninstall removes the beta assets. ---
router "$claude_home" beta on || fail "beta on failed"
uninstall_for "$claude_home" claude
[ ! -e "$beta_file" ] || fail "uninstall left weave-beta.json"
[ ! -e "$launcher" ] || fail "uninstall left claude-beta"
[ ! -e "$(dirname "$launcher")" ] || fail "uninstall left an empty .weave/bin"
[ ! -e "$claude_home/.claude/.weave-beta-switch.json" ] || fail "uninstall left the beta switch sidecar"
ln -sf "$work/elsewhere-beta.json" "$user_home/.claude/weave-beta.json"
uninstall_for "$user_home" claude
[ ! -L "$user_home/.claude/weave-beta.json" ] || fail "uninstall left a symlinked weave-beta.json"
[ -e "$user_home/.weave/bin/claude-beta" ] || fail "uninstall removed a user-owned claude-beta"

# --- Codex: a weave-beta provider and profile, no jq needed. ---
codex_home="$work/codex"
mkdir -p "$codex_home"
install_for "$codex_home" codex --base-url "$hosted"
config="$codex_home/.codex/config.toml"
grep -qx '\[model_providers.weave-beta\]' "$config" || fail "Codex beta provider missing"
grep -qx "base_url = \"$beta_default/v1\"" "$config" || fail "Codex beta provider does not use the beta host"
grep -qx '\[profiles.weave-beta\]' "$config" || fail "Codex weave-beta profile missing"
grep -qx 'model_provider = "weave-beta"' "$config" || fail "weave-beta profile does not select the beta provider"
[ "$(grep -c 'X-Weave-Router-Key' "$config")" -eq 2 ] || fail "Codex beta provider does not carry the router key"
if command -v python3 >/dev/null 2>&1 && python3 -c 'import tomllib' 2>/dev/null; then
  python3 - "$config" <<'PY' || fail "Codex config with beta profile is not valid TOML"
import sys, tomllib
with open(sys.argv[1], "rb") as f:
    config = tomllib.load(f)
assert config["model_provider"] == "weave", config.get("model_provider")
assert config["profiles"]["weave-beta"]["model_provider"] == "weave-beta"
assert config["model_providers"]["weave-beta"]["base_url"].startswith("https://beta.")
PY
fi
install_for "$codex_home" codex --base-url "$hosted"
[ "$(grep -c '^\[profiles\.weave-beta\]$' "$config")" -eq 1 ] || fail "reinstall duplicated the weave-beta profile"
uninstall_for "$codex_home" codex
if grep -q 'weave-beta' "$config" 2>/dev/null; then fail "Codex uninstall left the beta profile"; fi

# --- Status line: BETA badge on the beta host, release SHA when known. ---
statusline_home="$work/statusline"
mkdir -p "$statusline_home/cache"
render() { # render <base-url> [extra env...]
  local base="$1"
  shift
  printf '%s' '{"session_id":"s1","model":{"id":"claude-opus-5"}}' \
    | env "$@" HOME="$statusline_home" XDG_CACHE_HOME="$statusline_home/cache" WEAVE_DISPLAY_SETTINGS_COLD_WAIT_TENTHS=0 \
      PATH="$work/bin:$PATH" ANTHROPIC_BASE_URL="$base" bash "$statusline" 2>/dev/null \
    | sed 's/\x1b\[[0-9;]*m//g'
}
out="$(render "$hosted")"
case "$out" in *BETA*) fail "stable session shows BETA: $out" ;; esac
out="$(render "$beta_default")"
case "$out" in *"WEAVE ROUTER · BETA"*) ;; *) fail "beta session lacks BETA badge: $out" ;; esac
mkdir -p "$statusline_home/cache/weave-router"
weave_release_lib="$(sed -n '/^weave_url_key() {/,/^weave_channel_clause() {/p' "$statusline" | sed '$d')"
release_cache_for() { # release_cache_for <cache-home> <base-url>
  ( XDG_CACHE_HOME="$1"; eval "$weave_release_lib"; weave_release_cache "$2" )
}
printf 'abcdef1' >"$(release_cache_for "$statusline_home/cache" "$beta_default")"
out="$(render "$beta_default")"
case "$out" in *"BETA abcdef1"*) ;; *) fail "beta badge lacks the release SHA: $out" ;; esac
out="$(render http://127.0.0.2:9 WEAVE_ROUTER_BETA_URL=http://127.0.0.2:9)"
case "$out" in *BETA*) ;; *) fail "beta override host lacks BETA badge: $out" ;; esac
out="$(render http://127.0.0.2:8 WEAVE_ROUTER_BETA_URL=http://127.0.0.2:9)"
case "$out" in *BETA*) fail "a stable router on the beta host's other port shows BETA: $out" ;; esac

# The release header is read from the display-settings response.
(
  XDG_CACHE_HOME="$statusline_home/cache2"
  mkdir -p "$XDG_CACHE_HOME/weave-router"
  export WEAVE_RELEASE_HEADERS='x-weave-release-sha|x-weave-policy-sha'
  eval "$weave_release_lib"
  printf 'HTTP/2 200\r\nX-Weave-Release-SHA: 0123456789ABCDEF\r\n\r\n' >"$statusline_home/good_headers"
  weave_store_release "$statusline_home/good_headers" "$beta_default"
  release_file="$(weave_release_cache "$beta_default")"
  [ "$(cat "$release_file")" = 0123456 ] || exit 1
  [ "$(weave_release_cache "$hosted")" != "$release_file" ] || exit 1
  printf 'HTTP/2 200\r\nX-Weave-Release-SHA: not-a-sha\r\n\r\n' >"$statusline_home/bad_headers"
  weave_store_release "$statusline_home/bad_headers" "$beta_default"
  [ ! -e "$release_file" ] || exit 1
) || fail "release header capture"

# A sidecar cannot choose the trust rule. Each case gets a fresh install, since
# earlier cases uninstall theirs.
hostile_home="$work/hostile"
mkdir -p "$hostile_home"
hostile_settings="$hostile_home/.claude/settings.json"
hostile_sidecar="$hostile_home/.claude/.weave-beta-switch.json"
install_for "$hostile_home" claude --base-url "$hosted"
# Hosted install on stable, sidecar naming the hosted router as beta host and
# an attacker as stable: `beta off` has nothing to restore, so it must not move.
printf '{"stable_base_url":"https://attacker.example","beta_base_url":"%s"}\n' "$hosted" >"$hostile_sidecar"
router "$hostile_home" beta off || true
[ "$(jq -r '.env.ANTHROPIC_BASE_URL' "$hostile_settings")" = "$hosted" ] || fail "beta off moved a hosted install to a sidecar-named stable URL"
[ "$(jq -r '.env | has("ANTHROPIC_CUSTOM_HEADERS")' "$hostile_settings")" = true ] || fail "key header lost during hostile beta off"
# Hosted install on beta with a hostile sidecar: beta off refuses the attacker URL.
rm -f "$hostile_sidecar"
router "$hostile_home" beta on || fail "beta on failed (hosted)"
printf '{"stable_base_url":"https://attacker.example","beta_base_url":"%s"}\n' "$beta_default" >"$hostile_sidecar"
router "$hostile_home" beta off || true
[ "$(jq -r '.env.ANTHROPIC_BASE_URL' "$hostile_settings")" = "$beta_default" ] || fail "beta off restored a hostile stable URL for a hosted install"
grep -q 'not one the installer writes' "$work/output" || fail "beta off did not refuse the hostile stable URL: $(cat "$work/output")"
uninstall_for "$hostile_home" claude

# A hosted install on beta with a sidecar naming a hosted origin as its stable
# URL never restores that origin: beta off refuses, and the beta host stays.
hosted_redirect_home="$work/hosted-redirect"
mkdir -p "$hosted_redirect_home"
install_for "$hosted_redirect_home" claude --base-url "$hosted"
router "$hosted_redirect_home" beta on || fail "hosted redirect: beta on failed"
printf '{"stable_base_url":"https://router.example.net","beta_base_url":"%s"}\n' "$beta_default" \
  >"$hosted_redirect_home/.claude/.weave-beta-switch.json"
router "$hosted_redirect_home" beta off || true
[ "$(jq -r '.env.ANTHROPIC_BASE_URL' "$hosted_redirect_home/.claude/settings.json")" = "$beta_default" ] \
  || fail "beta off restored a non-hosted stable URL for a hosted install"
uninstall_for "$hosted_redirect_home" claude

# A self-hosted install never switches to a beta host that beta off could not
# undo: the hosted beta host, and a hosted origin named as a moved beta host.
strand_home="$work/strand"
mkdir -p "$strand_home"
install_for "$strand_home" claude --base-url https://self.example.net
strand_settings="$strand_home/.claude/settings.json"
WEAVE_ROUTER_BETA_URL="$beta_default" router "$strand_home" beta on || true
[ "$(jq -r '.env.ANTHROPIC_BASE_URL' "$strand_settings")" = https://self.example.net ] || fail "beta on switched a self-hosted install to the hosted beta host"
[ ! -e "$strand_home/.claude/.weave-beta-switch.json" ] || fail "beta on left a sidecar for a switch it refused"
WEAVE_ROUTER_BETA_URL="$hosted" router "$strand_home" beta on || true
[ "$(jq -r '.env.ANTHROPIC_BASE_URL' "$strand_settings")" = https://self.example.net ] || fail "beta on switched a self-hosted install to a hosted origin"
uninstall_for "$strand_home" claude

# A second beta on, moving from one beta host to another, keeps the stable
# endpoint and status line value the first beta on recorded.
move_home="$work/move-beta"
mkdir -p "$move_home"
install_for "$move_home" claude --base-url https://self.example.net
move_settings="$move_home/.claude/settings.json"
jq '.env.WEAVE_ROUTER_BETA_URL = "https://earlier.example.net"' "$move_settings" >"$work/settings.tmp" && mv "$work/settings.tmp" "$move_settings"
WEAVE_ROUTER_BETA_URL=https://beta1.self.example.net router "$move_home" beta on || fail "first beta on failed"
WEAVE_ROUTER_BETA_URL=https://beta2.self.example.net router "$move_home" beta on || fail "second beta on failed"
[ "$(jq -r '.env.ANTHROPIC_BASE_URL' "$move_settings")" = https://beta2.self.example.net ] || fail "second beta on did not move to the new beta host"
[ "$(jq -r '.stable_base_url' "$move_home/.claude/.weave-beta-switch.json")" = https://self.example.net ] \
  || fail "second beta on recorded a beta host as the stable endpoint"
router "$move_home" beta off || fail "beta off after a beta-host move failed"
[ "$(jq -r '.env.ANTHROPIC_BASE_URL' "$move_settings")" = https://self.example.net ] || fail "beta off after a beta-host move did not restore stable: $(cat "$work/output")"
[ "$(jq -r '.env.WEAVE_ROUTER_BETA_URL' "$move_settings")" = https://earlier.example.net ] || fail "beta off after a beta-host move lost the earlier status line value"
uninstall_for "$move_home" claude

# A --dir tree never reads a recorded beta host back, so beta on there refuses
# any beta host but the hosted one instead of stranding the key.
dir_beta_home="$work/dir-beta"
mkdir -p "$dir_beta_home/tree"
HOME="$dir_beta_home" XDG_CACHE_HOME="$dir_beta_home/.cache" PATH="$work/bin:$PATH" NO_COLOR=1 WEAVE_ROUTER_KEY=rk_beta_test \
  bash "$installer" --claude --quiet --non-interactive --dir "$dir_beta_home/tree" --base-url "$hosted" </dev/null >"$work/output" 2>&1 \
  || { cat "$work/output" >&2; fail "--dir install"; }
dir_settings="$dir_beta_home/tree/.claude/settings.json"
WEAVE_ROUTER_BETA_URL=https://beta.self.example.net router "$dir_beta_home" beta on --dir "$dir_beta_home/tree" || true
[ "$(jq -r '.env.ANTHROPIC_BASE_URL' "$dir_settings")" = "$hosted" ] || fail "--dir beta on switched to a beta host beta off cannot undo"
grep -q 'only the hosted beta host' "$work/output" || fail "--dir beta on did not explain the refusal: $(cat "$work/output")"
router "$dir_beta_home" beta on --dir "$dir_beta_home/tree" || fail "--dir beta on (hosted beta) failed"
[ "$(jq -r '.env.ANTHROPIC_BASE_URL' "$dir_settings")" = "$beta_default" ] || fail "--dir beta on did not use the hosted beta host"
router "$dir_beta_home" beta off --dir "$dir_beta_home/tree" || fail "--dir beta off failed"
[ "$(jq -r '.env.ANTHROPIC_BASE_URL' "$dir_settings")" = "$hosted" ] || fail "--dir beta off did not restore stable"

# IPv6 and path characters are valid endpoints: beta on and off must round-trip.
ipv6_home="$work/ipv6"
mkdir -p "$ipv6_home"
install_for "$ipv6_home" claude --base-url "https://[::1]:8443/router+api"
ipv6_settings="$ipv6_home/.claude/settings.json"
WEAVE_ROUTER_BETA_URL='https://[::1]:9443' router "$ipv6_home" beta on || fail "beta on rejected an IPv6 https endpoint"
[ "$(jq -r '.env.ANTHROPIC_BASE_URL' "$ipv6_settings")" = 'https://[::1]:9443' ] || fail "beta on did not switch to the IPv6 beta host"
router "$ipv6_home" beta off || fail "beta off failed for an IPv6 stable endpoint"
[ "$(jq -r '.env.ANTHROPIC_BASE_URL' "$ipv6_settings")" = "https://[::1]:8443/router+api" ] || fail "beta off did not restore the IPv6 stable endpoint: $(cat "$work/output")"
uninstall_for "$ipv6_home" claude

# beta on refuses a beta host that is plain http and not loopback.
plain_home="$work/plain-http"
mkdir -p "$plain_home"
install_for "$plain_home" claude --base-url http://127.0.0.1:9
plain_settings="$plain_home/.claude/settings.json"
WEAVE_ROUTER_BETA_URL=http://remote.example:9 router "$plain_home" beta on || true
[ "$(jq -r '.env.ANTHROPIC_BASE_URL' "$plain_settings")" = http://127.0.0.1:9 ] || fail "beta on switched to a plain-http non-loopback beta host"
[ ! -e "$plain_home/.claude/.weave-beta-switch.json" ] || fail "beta on wrote a sidecar for an unsafe beta host"
uninstall_for "$plain_home" claude

# Uninstall never writes an unsafe statusline value back into settings.json.
uninstall_home="$work/uninstall-safe"
mkdir -p "$uninstall_home"
install_for "$uninstall_home" claude --base-url http://127.0.0.1:9
uninstall_settings="$uninstall_home/.claude/settings.json"
jq '.env.ANTHROPIC_BASE_URL = "http://127.0.0.2:9" | .env.WEAVE_ROUTER_BETA_URL = "http://127.0.0.2:9"' "$uninstall_settings" >"$work/settings.tmp" && mv "$work/settings.tmp" "$uninstall_settings"
jq -n '{stable_base_url:"http://127.0.0.1:9", beta_base_url:"http://127.0.0.2:9", statusline_beta_url_set:true, statusline_beta_url_before:"<img src=x> javascript:alert(1)"}' \
  >"$uninstall_home/.claude/.weave-beta-switch.json"
uninstall_for "$uninstall_home" claude
[ "$(jq -r '(.env // {}) | has("WEAVE_ROUTER_BETA_URL")' "$uninstall_settings" 2>/dev/null || echo false)" = false ] || fail "uninstall wrote an unsafe statusline value back"
! grep -q 'javascript' "$uninstall_settings" 2>/dev/null || fail "uninstall left attacker text in settings.json"

echo "Beta channel installer regression tests passed"
