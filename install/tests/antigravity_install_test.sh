#!/usr/bin/env bash
# Regression tests for the Antigravity CLI install and uninstall lifecycle:
# a launcher named agy routes through the router without touching
# ~/.gemini/antigravity-cli/settings.json.

set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
installer="$script_dir/../install.sh"
uninstaller="$script_dir/../uninstall.sh"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
home="$work/home"
fake_bin="$work/bin"
mkdir -p "$home/.gemini/antigravity-cli" "$fake_bin"
cat >"$fake_bin/curl" <<'FAKE_CURL'
#!/usr/bin/env bash
case "${!#}" in
  http://127.0.0.1:9/validate|http://127.0.0.1:9/health) ;;
  *) exit 22 ;;
esac
while [ $# -gt 0 ]; do
  case "$1" in
    -o) printf '%s' '{}' >"$2"; shift 2 ;;
    -w) printf '200'; shift 2 ;;
    *) shift ;;
  esac
done
FAKE_CURL
cat >"$fake_bin/agy" <<'FAKE_AGY'
#!/usr/bin/env bash
printf 'key=%s\nbase=%s\nargs=%s\n' "${GEMINI_API_KEY:-}" "${GOOGLE_GEMINI_BASE_URL:-}" "$*"
FAKE_AGY
chmod +x "$fake_bin/curl" "$fake_bin/agy"
test_path="$fake_bin:$PATH"
settings="$home/.gemini/antigravity-cli/settings.json"
printf '%s\n' '{"theme":"dark"}' >"$settings"
launcher="$home/.weave/bin/agy"
key_file="$home/.weave/antigravity/router_key"

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

run() {
  env -u WEAVE_ROUTER_KEY HOME="$home" PATH="$test_path" NO_COLOR=1 "$@"
}

install_with_key() {
  run env WEAVE_ROUTER_KEY="$1" bash "$installer" --antigravity --quiet --non-interactive \
    --base-url http://127.0.0.1:9 --email dev@example.com >/dev/null 2>&1
}

install_with_key rk_antigravity_one || fail "install failed"

[ -x "$launcher" ] || fail "launcher is not executable"
[ "$(stat -c %a "$key_file" 2>/dev/null || stat -f %Lp "$key_file")" = "600" ] || fail "key file is not 0600"
[ "$(cat "$settings")" = '{"theme":"dark"}' ] || fail "settings.json was modified"
grep -Fq rk_antigravity_one "$launcher" && fail "launcher embeds the router key"

output="$(HOME="$home" PATH="$home/.weave/bin:$test_path" agy --print hi)"
[ "$output" = "$(printf 'key=rk_antigravity_one\nbase=http://127.0.0.1:9/antigravity\nargs=--settings {"modelProvider":"gemini"} --print hi')" ] \
  || fail "launcher did not exec the real agy with router env: $output"

install_with_key rk_antigravity_two || fail "reinstall failed"
output="$(HOME="$home" PATH="$home/.weave/bin:$test_path" agy)"
[ "$(head -n 1 <<<"$output")" = "key=rk_antigravity_two" ] || fail "reinstall did not rotate the key: $output"

run env WEAVE_ROUTER_KEY=rk_antigravity_two bash "$installer" update --antigravity --quiet >/dev/null 2>&1 \
  || fail "update failed"
grep -Fxq "endpoint='http://127.0.0.1:9/antigravity'" "$launcher" || fail "update replaced the saved endpoint"

run bash "$uninstaller" --antigravity --scope project >/dev/null 2>&1 && fail "project-scope uninstall was accepted"
[ -e "$launcher" ] || fail "project-scope uninstall removed the user launcher"

run bash "$uninstaller" --antigravity >/dev/null 2>&1 || fail "uninstall failed"
[ ! -e "$launcher" ] || fail "uninstall left the launcher"
[ ! -e "$key_file" ] || fail "uninstall left the key file"

printf '%s\n' '#!/usr/bin/env bash' 'echo mine' >"$launcher"
chmod +x "$launcher"
install_with_key rk_antigravity_three && fail "install overwrote a user-owned launcher"
[ "$(sed -n 2p "$launcher")" = "echo mine" ] || fail "user-owned launcher changed"
run bash "$uninstaller" --antigravity >/dev/null 2>&1 || fail "uninstall with a user-owned launcher failed"
[ -e "$launcher" ] || fail "uninstall removed a user-owned launcher"

run bash "$installer" --antigravity --scope project --non-interactive >/dev/null 2>&1 \
  && fail "--scope project was accepted"

echo "antigravity install tests passed"
