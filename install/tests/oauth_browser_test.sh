#!/usr/bin/env bash
# Regression tests for browser-launch behavior during OAuth logins.

set -euo pipefail
# The installer honours $BROWSER; keep these tests from launching a real browser.
unset BROWSER

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
installer="$script_dir/../install.sh"

work="$(mktemp -d)"
cleanup() {
  if [ -f "$work/pids" ]; then
    while read -r p; do
      kill "$p" 2>/dev/null || true
    done <"$work/pids"
  fi
  rm -rf "$work"
}
trap cleanup EXIT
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
cat >"$fake_bin/opencode" <<'FAKE_OPENCODE'
#!/usr/bin/env bash
if [ "${1:-}" = "--version" ]; then
  printf '%s\n' "${FAKE_OPENCODE_VERSION:-2.0.0}"
  exit 0
fi
exit 0
FAKE_OPENCODE
chmod +x "$fake_bin/opencode"

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

HOME="$home" XDG_CONFIG_HOME="$home/xdg" PATH="$fake_bin:$PATH" NO_COLOR=1 \
  WEAVE_ROUTER_KEY="rk_opencode_test" \
  bash "$installer" --opencode --dir "$install_dir" --quiet --non-interactive \
    --base-url http://127.0.0.1:9 >/dev/null 2>&1

launch_bin="$work/launch_bin"
OPENED_LOG="$work/opened.log"
export OPENED_LOG
PIDS_FILE="$work/pids"
export PIDS_FILE

run_login() {
  local out="$work/login.out" pid
  HOME="$home" XDG_CONFIG_HOME="$home/xdg" PATH="$launch_bin:$fake_bin:$PATH" NO_COLOR=1 \
    bash "$installer" login claude --dir "$install_dir" \
      --non-interactive --quiet >"$out" 2>&1 &
  pid=$!
  # Portable watchdog (no GNU timeout on stock macOS): give up after 20 seconds.
  (
    i=0
    while [ "$i" -lt 20 ] && kill -0 "$pid" 2>/dev/null; do
      sleep 1
      i=$((i + 1))
    done
    kill "$pid" 2>/dev/null || true
  ) >/dev/null 2>&1 &
  wait "$pid" || true
  cat "$out"
}

# a. A blocking opener must not hold up the login.
rm -rf "$launch_bin"; mkdir -p "$launch_bin"; : >"$OPENED_LOG"
for opener in xdg-open open rundll32.exe; do
  cat >"$launch_bin/$opener" <<STUB
#!/bin/sh
printf '%s\n' "\$*" >>"\$OPENED_LOG"
printf '%s\n' "\$\$" >>"\$PIDS_FILE"
exec sleep 30
STUB
  chmod +x "$launch_bin/$opener"
done
SECONDS=0
out_a="$(run_login)"
elapsed=$SECONDS
[ "$elapsed" -lt 10 ] || fail "login took ${elapsed}s, expected under 10s with a blocking opener"
found=0
for _ in $(seq 50); do
  if grep -F "https://claude.ai/oauth/authorize" "$OPENED_LOG" >/dev/null 2>&1; then
    found=1
    break
  fi
  sleep 0.1
done
[ "$found" = 1 ] || fail "blocking opener was never invoked with the OAuth URL"
printf '%s' "$out_a" | grep -F "Open this URL to continue:" >/dev/null || fail "missing Open this URL banner"
printf '%s' "$out_a" | grep -F "https://claude.ai/oauth/authorize" >/dev/null || fail "missing OAuth URL (a)"

# b. BROWSER is honoured over xdg-open (Linux and other non-Darwin shells).
case "$(uname -s)" in
Darwin*|MINGW*|MSYS*|CYGWIN*)
  echo "skipping BROWSER check on $(uname -s)"
  ;;
*)
  rm -rf "$launch_bin"; mkdir -p "$launch_bin"; : >"$OPENED_LOG"
  cat >"$launch_bin/fake-browser" <<STUB
#!/bin/sh
printf '%s\n' "\$*" >>"\$OPENED_LOG"
exit 0
STUB
  chmod +x "$launch_bin/fake-browser"
  cat >"$launch_bin/xdg-open" <<STUB
#!/bin/sh
printf 'xdg-open-called\n' >>"\$OPENED_LOG"
STUB
  chmod +x "$launch_bin/xdg-open"
  cat >"$launch_bin/open" <<STUB
#!/bin/sh
printf 'open-called\n' >>"\$OPENED_LOG"
exit 0
STUB
  chmod +x "$launch_bin/open"
  BROWSER="$launch_bin/fake-browser"
  export BROWSER
  run_login >/dev/null
  unset BROWSER
  found=0
  for _ in $(seq 50); do
    if grep -F "https://claude.ai/oauth/authorize" "$OPENED_LOG" >/dev/null 2>&1; then
      found=1
      break
    fi
    sleep 0.1
  done
  [ "$found" = 1 ] || fail "BROWSER stub never opened the OAuth URL"
  if grep -F "xdg-open-called" "$OPENED_LOG" >/dev/null 2>&1; then
    fail "xdg-open was called despite BROWSER"
  fi
  if grep -F "open-called" "$OPENED_LOG" >/dev/null 2>&1; then
    fail "open was called despite BROWSER"
  fi
  ;;
esac

# c. A failing launcher must not break the login.
rm -rf "$launch_bin"; mkdir -p "$launch_bin"; : >"$OPENED_LOG"
cat >"$launch_bin/xdg-open" <<'STUB'
#!/bin/sh
exit 1
STUB
chmod +x "$launch_bin/xdg-open"
cat >"$launch_bin/open" <<'STUB'
#!/bin/sh
exit 1
STUB
chmod +x "$launch_bin/open"
cat >"$launch_bin/rundll32.exe" <<'STUB'
#!/bin/sh
exit 1
STUB
chmod +x "$launch_bin/rundll32.exe"
out_c="$(run_login)"
printf '%s' "$out_c" | grep -F "https://claude.ai/oauth/authorize" >/dev/null || fail "missing OAuth URL (c)"
printf '%s' "$out_c" | grep -F "Claude login requires an interactive terminal" >/dev/null || fail "missing interactive terminal message"

echo "oauth_browser_test: ok"
