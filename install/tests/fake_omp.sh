# shellcheck shell=bash
# Sourced by installer tests that exercise --omp. write_fake_omp BIN STATE puts
# an `omp` on BIN that implements the subcommands the installer calls:
#   config get modelRoles --json   prints {"key":"modelRoles","value":{...}}
#   config set modelRoles <json>   replaces the record (as real omp does)
#   plugin list --json             prints {"npm":[{"name":...}]}
#   plugin install|uninstall NAME  add/remove a global plugin
# modelRoles live per PI_CODING_AGENT_DIR (STATE/roles/<cksum of the dir>.json,
# so distinct dirs never share a file); the state path is embedded with printf %q;
# plugins are global (STATE/plugins), like omp's ~/.omp/plugins. Every call is
# appended to STATE/calls.log as "<agent dir>|<args>". FAKE_OMP_FAIL_INSTALL=1
# makes `plugin install` fail; FAKE_OMP_FAIL_CONFIG_SET=1 makes `config set` fail.

write_fake_omp() {
  local bin="$1" state="$2"
  mkdir -p "$bin" "$state/roles"
  : >"$state/plugins"
  {
    printf '%s\n' '#!/usr/bin/env bash' 'set -euo pipefail'
    printf 'state=%q\n' "$state"
  } >"$bin/omp"
  cat >>"$bin/omp" <<'FAKE_OMP'
agent_dir="${PI_CODING_AGENT_DIR:-$HOME/.omp/agent}"
printf '%s|%s\n' "$agent_dir" "$*" >>"$state/calls.log"
roles_file="$state/roles/$(printf '%s' "$agent_dir" | cksum | tr ' ' _).json"
case "$1 ${2:-}" in
  "config get")
    [ "${3:-}" = "modelRoles" ] || exit 2
    jq -c '{key: "modelRoles", value: .}' "$roles_file" 2>/dev/null || printf '%s\n' '{"key":"modelRoles","value":{}}'
    ;;
  "config set")
    [ "${3:-}" = "modelRoles" ] || exit 2
    [ "${FAKE_OMP_FAIL_CONFIG_SET:-}" != "1" ] || { echo "config locked" >&2; exit 1; }
    printf '%s' "$4" | jq -e 'type == "object"' >/dev/null || exit 1
    printf '%s' "$4" | jq -c . >"$roles_file"
    ;;
  "plugin list")
    jq -R -s -c '{npm: [split("\n")[] | select(. != "") | {name: .}], git: [], marketplace: []}' "$state/plugins"
    ;;
  "plugin install")
    [ "${FAKE_OMP_FAIL_INSTALL:-}" != "1" ] || { echo "network down" >&2; exit 1; }
    grep -qxF "$3" "$state/plugins" || printf '%s\n' "$3" >>"$state/plugins"
    ;;
  "plugin uninstall")
    grep -qxF "$3" "$state/plugins" || { echo "✘ $3 is not installed" >&2; exit 1; }
    grep -vxF "$3" "$state/plugins" >"$state/plugins.tmp" || true
    mv "$state/plugins.tmp" "$state/plugins"
    ;;
  *) echo "fake omp: unsupported: $*" >&2; exit 2 ;;
esac
FAKE_OMP
  chmod +x "$bin/omp"
}

# fake_omp_roles STATE AGENT_DIR prints the stored modelRoles for AGENT_DIR.
fake_omp_roles() {
  local f
  f="$1/roles/$(printf '%s' "$2" | cksum | tr ' ' _).json"
  if [ -f "$f" ]; then cat "$f"; else printf '{}\n'; fi
}
