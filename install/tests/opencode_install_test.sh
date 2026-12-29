#!/usr/bin/env bash
# Regression tests for the OpenCode install, toggle, and uninstall lifecycle.

set -euo pipefail
# The installer honours $BROWSER; keep these tests from launching a real browser.
unset BROWSER

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
installer="$script_dir/../install.sh"
uninstaller="$script_dir/../uninstall.sh"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
home="$work/home"
install_dir="$work/opencode"
fake_bin="$work/bin"
mkdir -p "$home" "$install_dir" "$fake_bin"
cat >"$fake_bin/curl" <<'FAKE_CURL'
#!/usr/bin/env bash
[ "${!#}" = "http://127.0.0.1:9/validate" ] || exit 22
while [ $# -gt 0 ]; do
  case "$1" in
    -o) printf '%s' '{}' >"$2"; shift 2 ;;
    -w) printf '200'; shift 2 ;;
    *) shift ;;
  esac
done
FAKE_CURL
chmod +x "$fake_bin/curl"
# Never launch a real browser from the login checks below.
for opener in open xdg-open rundll32.exe; do printf '#!/bin/sh\nexit 0\n' >"$fake_bin/$opener"; chmod +x "$fake_bin/$opener"; done
cat >"$fake_bin/opencode" <<'FAKE_OPENCODE'
#!/usr/bin/env bash
if [ "${1:-}" = "--version" ]; then
  printf '%s\n' "${FAKE_OPENCODE_VERSION:-2.0.0}"
  exit 0
fi
exit 0
FAKE_OPENCODE
chmod +x "$fake_bin/opencode"
test_path="$fake_bin:$PATH"

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

run_install() {
  HOME="$home" XDG_CONFIG_HOME="$home/xdg" PATH="$test_path" NO_COLOR=1 \
    WEAVE_ROUTER_KEY="rk_opencode_test" \
    bash "$installer" --opencode --dir "$install_dir" --quiet --non-interactive \
      --base-url http://127.0.0.1:9 >/dev/null 2>&1
}

run_install_output() {
  HOME="$home" XDG_CONFIG_HOME="$home/xdg" PATH="$test_path" NO_COLOR=1 \
    WEAVE_ROUTER_KEY="rk_opencode_test" \
    bash "$installer" --opencode --dir "$install_dir" --non-interactive \
      --base-url http://127.0.0.1:9 2>&1
}

run_toggle() {
  HOME="$home" XDG_CONFIG_HOME="$home/xdg" PATH="$test_path" NO_COLOR=1 \
    bash "$installer" "$1" --opencode --dir "$install_dir" >/dev/null 2>&1
}

run_uninstall() {
  HOME="$home" XDG_CONFIG_HOME="$home/xdg" PATH="$test_path" NO_COLOR=1 \
    bash "$uninstaller" --opencode --dir "$install_dir" >/dev/null 2>&1
}

config="$install_dir/opencode.json"
parked="$install_dir/.weave-parked.json"
legacy_plugin_dir="$install_dir/.weave"
mkdir -p "$legacy_plugin_dir"
printf '%s\n' 'export default legacyPlugin' >"$legacy_plugin_dir/opencode-weave.ts"
printf '%s\n' 'export const legacyDirectives = true' >"$legacy_plugin_dir/directives.ts"
printf '%s\n' 'export const legacyClassifier = true' >"$legacy_plugin_dir/classifier-thread.ts"
cat >"$config" <<'JSON'
{
  "$schema": "https://opencode.ai/config.json",
  "model": "anthropic/claude-sonnet-4-5",
  "provider": {"other": {"name": "Other"}},
  "providers": {
    "weave": {"name": "Legacy Weave"},
    "weave-claude": {"name": "Legacy Claude"},
    "weave-codex": {"name": "Legacy Codex"},
    "other": {"name": "Other legacy provider"}
  },
  "plugin": ["user-plugin", "/legacy/.weave/opencode-weave.ts"],
  "mcp": {"keep": {"type": "local"}}
}
JSON

v1_dir="$work/opencode-v1"
mkdir -p "$v1_dir"
if ! HOME="$home" XDG_CONFIG_HOME="$home/xdg" PATH="$test_path" NO_COLOR=1 \
    WEAVE_ROUTER_KEY="rk_opencode_test" FAKE_OPENCODE_VERSION="1.19.6" \
    bash "$installer" --opencode --dir "$v1_dir" --quiet --non-interactive \
      --base-url http://127.0.0.1:9 >/dev/null 2>"$work/opencode-v1.err"; then
  fail "install rejected OpenCode v1: $(cat "$work/opencode-v1.err")"
fi
[ -f "$v1_dir/opencode.json" ] || \
  fail "OpenCode v1 install did not write opencode.json"
[ "$(jq -r '.model' "$v1_dir/opencode.json")" = "weave/auto" ] || \
  fail "OpenCode v1 install did not activate weave/auto"

symlink_dir="$work/opencode-symlink"
mkdir -p "$symlink_dir" "$work/symlink-target"
ln -s "$work/symlink-target" "$symlink_dir/.weave"
if (umask 022 && HOME="$home" XDG_CONFIG_HOME="$home/xdg" PATH="$test_path" NO_COLOR=1 \
    WEAVE_ROUTER_KEY="rk_opencode_test" \
    bash "$installer" --opencode --dir "$symlink_dir" --quiet --non-interactive \
      --base-url http://127.0.0.1:9 >/dev/null 2>&1); then
  fail "install wrote through a legacy plugin directory symlink"
fi
[ ! -e "$symlink_dir/opencode.json" ] || fail "install wrote the router key before rejecting the legacy symlink"

run_install
# Reinstall must upgrade the legacy 128K managed context limit.
# A model the user declared for `opencode run --model weave/<model>` must
# survive re-install.
jq '.provider.weave.models.auto.limit.context = 128000
  | .provider.weave.models["qwen/qwen3-coder-next"] = {"name": "Qwen3 Coder Next"}' "$config" >"$config.tmp"
mv "$config.tmp" "$config"
install_output="$(run_install_output)"
grep -Fq "npx @weave-os/router login claude" <<<"$install_output" || fail "install did not print the managed enrollment command"
grep -Fq "npx @weave-os/router login codex" <<<"$install_output" || fail "install did not print the managed Codex enrollment command"
login_output="$(HOME="$home" XDG_CONFIG_HOME="$home/xdg" PATH="$test_path" NO_COLOR=1 \
  bash "$installer" login claude --dir "$install_dir" --non-interactive --quiet 2>&1 || true)"
grep -Fq "Claude login requires an interactive terminal" <<<"$login_output" || fail "managed login did not reuse the OpenCode install"
if grep -Fq "Weave Router is not installed" <<<"$login_output"; then
  fail "managed login ignored the OpenCode install endpoint"
fi
# A Claude install that already resolves an endpoint but carries no key must
# keep that endpoint: the OpenCode key only fills in when it belongs to the
# same router, never by swapping the endpoint underneath the caller.
claude_settings_dir="$install_dir/.claude"
mkdir -p "$claude_settings_dir"
printf '%s\n' '{"env":{"ANTHROPIC_BASE_URL":"http://127.0.0.1:8"}}' >"$claude_settings_dir/settings.json"
login_output="$(HOME="$home" XDG_CONFIG_HOME="$home/xdg" PATH="$test_path" NO_COLOR=1 \
  bash "$installer" login claude --dir "$install_dir" --non-interactive --quiet 2>&1 || true)"
grep -Fq "No router key found" <<<"$login_output" || fail "managed login sent the OpenCode key to a different Claude endpoint"
printf '%s\n' '{"env":{"ANTHROPIC_BASE_URL":"http://127.0.0.1:9/"}}' >"$claude_settings_dir/settings.json"
login_output="$(HOME="$home" XDG_CONFIG_HOME="$home/xdg" PATH="$test_path" NO_COLOR=1 \
  bash "$installer" login claude --dir "$install_dir" --non-interactive --quiet 2>&1 || true)"
grep -Fq "Claude login requires an interactive terminal" <<<"$login_output" || fail "managed login did not reuse the OpenCode key for the matching Claude endpoint"
rm -rf "$claude_settings_dir"
[ "$(jq -r '.model' "$config")" = "weave/auto" ] || fail "install did not activate weave/auto"
[ "$(jq -r '.direct_model' "$parked")" = "anthropic/claude-sonnet-4-5" ] || fail "install did not park the previous model"
[ "$(jq -r '.provider.weave.models.auto.limit.context' "$config")" = "500000" ] || fail "reinstall did not update the old context limit to 500000"
[ "$(jq -r '.provider.weave.models.auto.limit.output' "$config")" = "32000" ] || fail "virtual model output limit is missing"
[ "$(jq -r '.provider.weave.models.auto.reasoning' "$config")" = "true" ] || fail "virtual model reasoning capability is missing"
[ "$(jq -r '.provider.weave.models.auto.attachment' "$config")" = "true" ] || fail "virtual model attachment capability is missing"
[ "$(jq -r '.provider.weave.models["qwen/qwen3-coder-next"].name' "$config")" = "Qwen3 Coder Next" ] || fail "reinstall dropped a user-declared weave model"
[ "$(jq -r '.provider.weave.options.headers["X-Weave-Model-Passthrough"]' "$config")" = "1" ] || fail "install did not send the model passthrough header"
[ "$(jq -r '.provider.weave.options.headers["X-App"]' "$config")" = "opencode" ] || fail "install dropped the X-App header"
# A non-object provider.weave must still be repaired, not abort the merge.
for broken in false '"weave"' '[]' '{"models": "bad"}'; do
  jq --argjson broken "$broken" '.provider.weave = $broken' "$config" >"$config.tmp"
  mv "$config.tmp" "$config"
  run_install
  [ "$(jq -r '.provider.weave.models.auto.limit.context' "$config")" = "500000" ] || fail "reinstall did not repair provider.weave=$broken"
done
[ "$(jq -r '.provider.other.name' "$config")" = "Other" ] || fail "install replaced an unrelated provider"
[ "$(jq -r '(.providers // {}) | has("weave")' "$config")" = "false" ] || fail "install left the legacy providers.weave block"
[ "$(jq -r '(.providers // {}) | has("weave-claude")' "$config")" = "false" ] || fail "install left the legacy providers.weave-claude block"
[ "$(jq -r '(.providers // {}) | has("weave-codex")' "$config")" = "false" ] || fail "install left the legacy providers.weave-codex block"
[ "$(jq -r '.providers.other.name' "$config")" = "Other legacy provider" ] || fail "install removed an unrelated legacy provider"

[ "$(jq -r '.mcp.keep.type' "$config")" = "local" ] || fail "install replaced unrelated MCP config"
[ "$(jq -r '.plugin | index("user-plugin") != null' "$config")" = "true" ] || fail "install removed a user plugin"
[ "$(jq -r '[.plugin[]? | select(tostring | endswith("/opencode-weave.ts"))] | length' "$config")" = "0" ] || fail "install kept a legacy plugin registration"
[ ! -e "$legacy_plugin_dir/opencode-weave.ts" ] || fail "install left the legacy plugin file"
[ ! -e "$legacy_plugin_dir/directives.ts" ] || fail "install left the legacy directive hook"
[ ! -e "$legacy_plugin_dir/classifier-thread.ts" ] || fail "install left the legacy classifier hook"
[ -f "$install_dir/.opencode/commands/fm.md" ] || fail "--dir commands were not installed beside the config"
[ ! -e "$home/xdg/opencode/commands/fm.md" ] || fail "--dir install mutated global OpenCode commands"
case "$(uname -s)" in
  Darwin) mode="$(stat -f '%Lp' "$config")" ;;
  *) mode="$(stat -c '%a' "$config")" ;;
esac
[ "$mode" = "600" ] || fail "opencode.json mode is $mode, expected 600"

run_toggle off
[ "$(jq -r '.model' "$config")" = "anthropic/claude-sonnet-4-5" ] || fail "off did not restore the previous model"

# A direct model selected while off becomes the next exact restore target.
jq '.model = "google/gemini-3.8-flash"' "$config" >"$config.tmp"
mv "$config.tmp" "$config"
run_toggle on
[ "$(jq -r '.model' "$config")" = "weave/auto" ] || fail "on did not reactivate weave/auto"
run_toggle off
[ "$(jq -r '.model' "$config")" = "google/gemini-3.8-flash" ] || fail "off did not restore the latest direct model"
run_toggle on

# The multi-client status report carries an OpenCode row: on while weave/auto
# is the default model, off once a direct model is restored, and not set up
# when no weave provider was ever installed.
run_status_row() {
  HOME="$home" XDG_CONFIG_HOME="$home/xdg" PATH="$test_path" NO_COLOR=1 \
    bash "$installer" status --opencode --dir "$1" 2>&1
}
status_output="$(run_status_row "$install_dir")"
grep -Eq 'OpenCode +on \(' <<<"$status_output" || fail "status did not report OpenCode on"
run_toggle off
status_output="$(run_status_row "$install_dir")"
grep -Fq "OpenCode     off (uses its direct model)" <<<"$status_output" || fail "status did not report OpenCode off"
grep -Fq "on --opencode" <<<"$status_output" || fail "status off row did not print the turn-on command"
run_toggle on
status_output="$(run_status_row "$install_dir")"
grep -Eq 'OpenCode +on \(' <<<"$status_output" || fail "status did not report OpenCode on again"
mkdir -p "$work/opencode-absent"
status_output="$(run_status_row "$work/opencode-absent")"
grep -Eq 'OpenCode +not set up' <<<"$status_output" || fail "status did not report OpenCode not set up"
grep -Fq -- "--opencode" <<<"$status_output" || fail "status not-set-up row did not print the add command"

# A symlinked opencode.json is not trusted as an install, and control
# characters in the stored endpoint never reach the terminal.
symlink_status_dir="$work/opencode-status-symlink"
mkdir -p "$symlink_status_dir" "$work/opencode-status-target"
cp "$config" "$work/opencode-status-target/opencode.json"
ln -s "$work/opencode-status-target/opencode.json" "$symlink_status_dir/opencode.json"
# An owned parked sidecar beside the untrusted config must not flip the row to
# off: the parked file is also written while routing is on.
printf '%s\n' '{"direct_model":"anthropic/claude-sonnet-4-5","router_model":"weave/auto"}' \
  >"$symlink_status_dir/.weave-parked.json"
# General status, not --opencode: the explicit target setup refuses the symlink
# and exits, while the multi-client report should simply not trust the config.
status_output="$(HOME="$home" XDG_CONFIG_HOME="$home/xdg" PATH="$test_path" NO_COLOR=1 \
  bash "$installer" status --dir "$symlink_status_dir" 2>&1)"
grep -Eq 'OpenCode +not set up' <<<"$status_output" || fail "status trusted a symlinked opencode.json"

esc_path_dir="$work/$(printf 'oc\033[31mEVIL')"
mkdir -p "$esc_path_dir"
cp "$config" "$esc_path_dir/opencode.json"
# No baseURL: the missing-endpoint problem line prints the config path too, so
# this covers its sanitisation as well as the on row's.
jq 'del(.provider.weave.options.baseURL)' "$esc_path_dir/opencode.json" >"$esc_path_dir/tmp.json"
mv "$esc_path_dir/tmp.json" "$esc_path_dir/opencode.json"
status_output="$(HOME="$home" XDG_CONFIG_HOME="$home/xdg" PATH="$test_path" NO_COLOR=1 \
  bash "$installer" status --dir "$esc_path_dir" 2>&1)"
if printf '%s' "$status_output" | grep -q "$(printf '\033')"; then
  fail "status printed raw control characters from the config path"
fi

esc_dir="$work/opencode-status-escapes"
mkdir -p "$esc_dir"
jq --arg url "$(printf 'http://127.0.0.1:9/v1\033[31mEVIL')" \
  '.provider.weave.options.baseURL = $url' "$config" >"$esc_dir/opencode.json"
# A Claude endpoint under the install dir gives the key check a clean base URL
# to mismatch against, so only the OpenCode row's own printing of the escaped
# endpoint is exercised.
mkdir -p "$esc_dir/.claude"
printf '%s\n' '{"env":{"ANTHROPIC_BASE_URL":"http://127.0.0.1:8"}}' >"$esc_dir/.claude/settings.json"
status_output="$(HOME="$home" XDG_CONFIG_HOME="$home/xdg" PATH="$test_path" NO_COLOR=1 \
  bash "$installer" status --dir "$esc_dir" 2>&1)"
if printf '%s' "$status_output" | grep -q "$(printf '\033')"; then
  fail "status printed raw control characters from opencode.json"
fi
grep -Fq "different router" <<<"$status_output" || fail "status did not flag the mismatched endpoint"
mkdir -p "$legacy_plugin_dir"
printf '%s\n' 'export default legacyPlugin' >"$legacy_plugin_dir/opencode-weave.ts"
printf '%s\n' 'export const legacyDirectives = true' >"$legacy_plugin_dir/directives.ts"
printf '%s\n' 'export const legacyClassifier = true' >"$legacy_plugin_dir/classifier-thread.ts"
jq --arg plugin "$legacy_plugin_dir/opencode-weave.ts" \
  '.plugin += [$plugin] | .providers.weave = {name: "Legacy Weave"} | .providers["weave-codex"] = {name: "Legacy Codex"} | .providers["weave-claude"] = {name: "Legacy Claude"}' \
  "$config" >"$config.tmp"
mv "$config.tmp" "$config"
run_uninstall
[ "$(jq -r '.model' "$config")" = "google/gemini-3.8-flash" ] || fail "uninstall did not restore the direct model"
[ "$(jq -r '(.provider // {}) | has("weave")' "$config")" = "false" ] || fail "uninstall left the Weave provider"
[ "$(jq -r '(.providers // {}) | has("weave")' "$config")" = "false" ] || fail "uninstall left legacy providers.weave"
[ "$(jq -r '(.providers // {}) | has("weave-codex")' "$config")" = "false" ] || fail "uninstall left legacy providers.weave-codex"
[ "$(jq -r '(.providers // {}) | has("weave-claude")' "$config")" = "false" ] || fail "uninstall left legacy providers.weave-claude"
[ "$(jq -r '.providers.other.name' "$config")" = "Other legacy provider" ] || fail "uninstall removed an unrelated legacy provider"
[ "$(jq -r '.plugin | index("user-plugin") != null' "$config")" = "true" ] || fail "uninstall removed a user plugin"
[ "$(jq -r '[.plugin[]? | select(tostring | endswith("/opencode-weave.ts"))] | length' "$config")" = "0" ] || fail "uninstall left the legacy plugin registration"
[ ! -e "$legacy_plugin_dir/opencode-weave.ts" ] || fail "uninstall left the legacy plugin"
[ ! -e "$legacy_plugin_dir/directives.ts" ] || fail "uninstall left the legacy directive hook"
[ ! -e "$legacy_plugin_dir/classifier-thread.ts" ] || fail "uninstall left the legacy classifier hook"
[ ! -e "$legacy_plugin_dir" ] || fail "uninstall left the empty legacy plugin directory"
[ ! -e "$parked" ] || fail "uninstall left the parked model"
[ ! -e "$install_dir/.opencode/commands/fm.md" ] || fail "uninstall left managed commands"

echo "OpenCode installer lifecycle passed"
