#!/usr/bin/env bash

set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
installer="${INSTALLER:-$script_dir/../install.sh}"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

fake_bin="$work/bin"
mkdir -p "$fake_bin"
printf '%s\n' '#!/usr/bin/env bash' 'exit 22' >"$fake_bin/curl"
chmod +x "$fake_bin/curl"

run_install() {
  local home="$1"
  shift
  HOME="$home" XDG_CACHE_HOME="$home/.cache" PATH="$fake_bin:$PATH" \
    NO_COLOR=1 WEAVE_ROUTER_KEY="rk_test" \
    bash "$installer" --claude --quiet --non-interactive \
      --base-url http://127.0.0.1:9 "$@" </dev/null >/dev/null 2>&1
}

user_home="$work/user"
mkdir -p "$user_home"
run_install "$user_home" --scope user
test "$(jq -r '.env.ENABLE_TOOL_SEARCH' "$user_home/.claude/settings.json")" = "true"
auto_mode_server() { jq -r '.env.CLAUDE_CODE_AUTO_MODE_SERVER' "$1"; }
seed_auto_mode_server() { tmp="$(jq --arg v "$2" '.env.CLAUDE_CODE_AUTO_MODE_SERVER = $v' "$1")" && printf '%s\n' "$tmp" >"$1"; }
test "$(auto_mode_server "$user_home/.claude/settings.json")" = "null"
seed_auto_mode_server "$user_home/.claude/settings.json" 0
run_install "$user_home" --scope user
test "$(auto_mode_server "$user_home/.claude/settings.json")" = "null"
seed_auto_mode_server "$user_home/.claude/settings.json" 1
run_install "$user_home" --scope user
test "$(auto_mode_server "$user_home/.claude/settings.json")" = "1"

project_home="$work/project-home"
project="$work/project"
mkdir -p "$project_home" "$project"
git -C "$project" init -q
(cd "$project" && run_install "$project_home" --scope project)
test "$(jq -r '.env.ENABLE_TOOL_SEARCH' "$project/.claude/settings.json")" = "true"
test "$(auto_mode_server "$project/.claude/settings.json")" = "null"
test "$(auto_mode_server "$project/.claude/settings.local.json")" = "null"
seed_auto_mode_server "$project/.claude/settings.local.json" 0
(cd "$project" && run_install "$project_home" --scope project)
test "$(auto_mode_server "$project/.claude/settings.local.json")" = "null"

toggle_project() {
  (cd "$project" && HOME="$project_home" XDG_CACHE_HOME="$project_home/.cache" PATH="$fake_bin:$PATH" NO_COLOR=1 \
    bash "$installer" "$1" --claude --scope project </dev/null >/dev/null 2>&1)
}
seed_auto_mode_server "$project/.claude/settings.local.json" 0
toggle_project off
test "$(auto_mode_server "$project/.claude/settings.local.json")" = "null"
toggle_project on
test "$(auto_mode_server "$project/.claude/settings.local.json")" = "null"
jq -e '.env.ANTHROPIC_CUSTOM_HEADERS | test("X-Weave-Router-Key:")' "$project/.claude/settings.local.json" >/dev/null

own_home="$work/own-opt-out"
mkdir -p "$own_home/.claude"
printf '{"env":{"CLAUDE_CODE_AUTO_MODE_SERVER":"0"}}\n' >"$own_home/.claude/settings.json"
run_install "$own_home" --scope user
test "$(auto_mode_server "$own_home/.claude/settings.json")" = "0"

uninstaller="$script_dir/../uninstall.sh"
seed_auto_mode_server "$project/.claude/settings.json" 0
seed_auto_mode_server "$project/.claude/settings.local.json" 0
(cd "$project" && HOME="$project_home" XDG_CACHE_HOME="$project_home/.cache" PATH="$fake_bin:$PATH" NO_COLOR=1 \
  bash "$uninstaller" --claude --scope project </dev/null >/dev/null 2>&1)
test "$(auto_mode_server "$project/.claude/settings.json")" = "0"
test "$(jq -r '.env.CLAUDE_CODE_AUTO_MODE_SERVER // "null"' "$project/.claude/settings.local.json" 2>/dev/null || echo null)" = "null"

echo "Claude tool-search and auto-mode installer regression tests passed"
