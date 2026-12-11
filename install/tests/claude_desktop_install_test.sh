#!/usr/bin/env bash
# Regression tests for the Claude Desktop install, re-install, and uninstall
# lifecycle: a local proxy service, an api.anthropic.com certificate trusted by
# the OS, and the OS auto-proxy pointed at the proxy's PAC file. Claude Code's
# settings.json is never touched.

set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
installer="$script_dir/../install.sh"
uninstaller="$script_dir/../uninstall.sh"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
home="$work/home"
fake_bin="$work/bin"
state="$work/state"
calls="$work/calls.log"
mkdir -p "$home" "$fake_bin" "$state"
: >"$calls"

events="$work/events.log"
: >"$events"

# Client events are logged as "<router key> <body>"; everything else is a probe.
cat >"$fake_bin/curl" <<'FAKE_CURL'
#!/usr/bin/env bash
if [ "${!#}" = "http://127.0.0.1:9/v1/client-events" ]; then
  body="" key=""
  while [ $# -gt 0 ]; do
    case "$1" in
      --data-binary) body="$2"; shift 2 ;;
      --header) key="$(sed -n 's/^X-Weave-Router-Key: //p' "${2#@}")"; shift 2 ;;
      *) shift ;;
    esac
  done
  printf '%s %s\n' "$key" "$body" >>"$EVENT_LOG"
  exit 0
fi
case "${!#}" in
  http://127.0.0.1:9/validate|http://127.0.0.1:9/health|http://127.0.0.1:47821/health) ;;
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
# The OS tools record their calls; networksetup and gsettings also keep state
# so the installer and uninstaller see what was set before.
cat >"$fake_bin/fake-os-tool" <<FAKE_OS
#!/usr/bin/env bash
tool="\$(basename "\$0")"
printf '%s %s\n' "\$tool" "\$*" >>"$calls"
case "\$tool \$1" in
  "sudo "*) exit 0 ;;
  "security verify-cert") exit 1 ;;
  "launchctl bootstrap")
    attempts=\$(( \$(cat "$state/bootstrap_attempts" 2>/dev/null || echo 0) + 1 ))
    echo "\$attempts" >"$state/bootstrap_attempts"
    [ "\$attempts" -gt "\${FAKE_BOOTSTRAP_FAILURES:-0}" ] || exit 5 ;;
  "security remove-trusted-cert") [ -z "\${FAKE_TRUST_REMOVAL_FAILS:-}" ] || exit 1 ;;
  "networksetup -listallnetworkservices") printf 'An asterisk (*) denotes that a network service is disabled.\nWi-Fi\n*Old VPN\n' ;;
  "networksetup -getautoproxyurl") printf 'URL: %s\nEnabled: No\n' "\$(cat "$state/pac" 2>/dev/null || echo '(null)')" ;;
  "networksetup -setautoproxyurl") printf '%s' "\$3" >"$state/pac" ;;
  "gsettings get") if [ "\$3" = mode ]; then cat "$state/mode" 2>/dev/null || echo "'none'"; else echo "'\$(cat "$state/pac" 2>/dev/null)'"; fi ;;
  "gsettings set") if [ "\$3" = mode ]; then echo "'\$4'" >"$state/mode"; else printf '%s' "\$4" >"$state/pac"; fi ;;
esac
exit 0
FAKE_OS
for tool in systemctl launchctl security networksetup gsettings sudo; do
  ln -s fake-os-tool "$fake_bin/$tool"
done
# shellcheck disable=SC2016 # expands inside the fake, not here
printf '#!/usr/bin/env bash\nprintf "%%s\\n" "${FAKE_UNAME:-Linux}"\n' >"$fake_bin/uname"
chmod +x "$fake_bin"/*
test_path="$fake_bin:$PATH"

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

run() {
  env -u WEAVE_ROUTER_KEY -u WEAVE_ROUTER_URL -u WEAVE_USER_EMAIL -u WEAVE_USER_NAME -u WEAVE_SETUP_IDENTITY_RESOLVED -u WEAVE_SETUP_SHARED_EMAIL -u XDG_CONFIG_HOME -u WEAVE_DESKTOP_CERT_DIR HOME="$home" PATH="$test_path" NO_COLOR=1 EVENT_LOG="$events" "$@"
}

install_desktop() {
  run "$@" bash "$installer" --claude-desktop --non-interactive --base-url http://127.0.0.1:9 --email dev@example.com
}

reset_os() {
  : >"$calls"
  rm -f "$state/pac" "$state/mode" "$state/bootstrap_attempts"
}

shim_dir="$home/.weave-router/desktop-shim"
config="$shim_dir/config.json"
unit="$home/.config/systemd/user/weave-router-desktop-shim.service"
plist="$home/Library/LaunchAgents/ai.workweave.router-desktop-shim.plist"
pac_url="http://127.0.0.1:47821/proxy.pac"

out="$(install_desktop env WEAVE_ROUTER_KEY=rk_desktop_test 2>&1)" || fail "install failed: $out"

[ "$(jq -r '.router_key' "$config")" = "rk_desktop_test" ] || fail "router key not stored"
[ "$(jq -r '.router_base_url' "$config")" = "http://127.0.0.1:9" ] || fail "router base URL not stored"
[ "$(jq -r '.listen_port' "$config")" = "47821" ] || fail "default port not stored"
[ "$(jq -r '.user_email' "$config")" = "dev@example.com" ] || fail "user_email not stored"
[ "$(jq 'has("user_name")' "$config")" = "false" ] || fail "unset user_name should be omitted"
[ "$(stat -c %a "$config" 2>/dev/null || stat -f %Lp "$config")" = "600" ] || fail "config holding the key is not 0600"
[ "$(stat -c %a "$shim_dir/leaf-key.pem" 2>/dev/null || stat -f %Lp "$shim_dir/leaf-key.pem")" = "600" ] || fail "leaf key is not 0600"
openssl verify -CAfile "$shim_dir/ca.pem" "$shim_dir/leaf.pem" >/dev/null || fail "leaf is not signed by the trusted CA"
openssl x509 -in "$shim_dir/leaf.pem" -noout -ext subjectAltName | grep -q 'DNS:api.anthropic.com' || fail "leaf is not for api.anthropic.com"
openssl x509 -in "$shim_dir/ca.pem" -noout -ext nameConstraints | grep -q 'DNS:api.anthropic.com' || fail "CA is not limited to api.anthropic.com"
[ ! -e "$shim_dir/ca-key.pem" ] || fail "CA private key was left on disk"
cmp -s "$script_dir/../desktop-shim.js" "$shim_dir/desktop-shim.js" || fail "proxy script not copied next to its config"
grep -Fq "ExecStart=\"$(command -v node)\" \"$shim_dir/desktop-shim.js\" \"$config\"" "$unit" || fail "systemd unit does not run the proxy: $(cat "$unit")"
grep -Fq "systemctl --user restart weave-router-desktop-shim.service" "$calls" || fail "service not (re)started"
grep -Fq "sudo install -m 644 $shim_dir/ca.pem /usr/local/share/ca-certificates/weave-router-claude-desktop.crt" "$calls" || fail "CA not added to the system trust store: $(cat "$calls")"
grep -Fq "sudo update-ca-certificates" "$calls" || fail "system trust store not refreshed"
[ "$(cat "$state/pac")" = "$pac_url" ] || fail "GNOME auto-proxy not pointed at the PAC"
[ "$(cat "$state/mode")" = "'auto'" ] || fail "GNOME proxy mode not set to auto"
[ ! -e "$home/.claude/settings.json" ] || fail "Claude Code settings.json was touched"
grep -Fq "quit and reopen Claude Desktop" <<<"$out" || fail "next step not printed: $out"

# A re-install reuses the stored key and keeps the CA the OS already trusts.
ca_before="$(cat "$shim_dir/ca.pem")"
install_desktop >/dev/null 2>&1 || fail "re-install without a key in env failed"
[ "$(jq -r '.router_key' "$config")" = "rk_desktop_test" ] || fail "re-install lost the stored key"
[ "$(cat "$shim_dir/ca.pem")" = "$ca_before" ] || fail "re-install replaced the trusted CA"

# A re-install without --base-url keeps the proxy's endpoint.
run bash "$installer" --claude-desktop --non-interactive --email dev@example.com >/dev/null 2>&1 || fail "re-install without --base-url failed"
[ "$(jq -r '.router_base_url' "$config")" = "http://127.0.0.1:9" ] || fail "re-install retargeted the proxy at the hosted default"

# Identity config: WEAVE_USER_NAME is stored alongside email, re-install without
# identity flags preserves both, changing --email updates user_email, and opting
# out clears both fields from config.json.
run env WEAVE_USER_NAME="Ada Lovelace" bash "$installer" --claude-desktop --non-interactive --email dev@example.com >/dev/null 2>&1 || fail "install with WEAVE_USER_NAME failed"
[ "$(jq -r '.user_email' "$config")" = "dev@example.com" ] || fail "user_email lost when setting WEAVE_USER_NAME"
[ "$(jq -r '.user_name' "$config")" = "Ada Lovelace" ] || fail "user_name not stored"

run bash "$installer" --claude-desktop --non-interactive >/dev/null 2>&1 || fail "re-install without identity flags failed"
[ "$(jq -r '.user_email' "$config")" = "dev@example.com" ] || fail "re-install dropped stored user_email"
[ "$(jq -r '.user_name' "$config")" = "Ada Lovelace" ] || fail "re-install dropped stored user_name"

run bash "$installer" --claude-desktop --non-interactive --email updated@example.com >/dev/null 2>&1 || fail "re-install with new --email failed"
[ "$(jq -r '.user_email' "$config")" = "updated@example.com" ] || fail "re-install did not update user_email"
[ "$(jq -r '.user_name' "$config")" = "Ada Lovelace" ] || fail "re-install with new --email dropped user_name"

run env WEAVE_SETUP_IDENTITY_RESOLVED=1 WEAVE_SETUP_SHARED_EMAIL="" bash "$installer" --claude-desktop --non-interactive >/dev/null 2>&1 || fail "re-install opting out of identity failed"
[ "$(jq 'has("user_email")' "$config")" = "false" ] || fail "opt-out re-install did not clear user_email"
[ "$(jq 'has("user_name")' "$config")" = "false" ] || fail "opt-out re-install did not clear user_name"

# Fresh install with no email omits both identity fields.
anon_home="$work/anon-home"
mkdir -p "$anon_home"
run env HOME="$anon_home" WEAVE_ROUTER_KEY=rk_anon_test bash "$installer" --claude-desktop --non-interactive --base-url http://127.0.0.1:9 >/dev/null 2>&1 || fail "anonymous install failed"
anon_config="$anon_home/.weave-router/desktop-shim/config.json"
[ "$(jq 'has("user_email")' "$anon_config")" = "false" ] || fail "anonymous install wrote user_email"
[ "$(jq 'has("user_name")' "$anon_config")" = "false" ] || fail "anonymous install wrote user_name"

# A first install takes the endpoint and key from the Claude Code CLI install,
# since a key is only admitted on its own fleet.
cli_home="$work/cli-home"
mkdir -p "$cli_home/.claude"
jq -n '{env: {ANTHROPIC_BASE_URL: "http://127.0.0.1:9/", ANTHROPIC_CUSTOM_HEADERS: "X-Weave-Router-Key: rk_cli_test\nX-Weave-User-Email: dev@example.com"}}' >"$cli_home/.claude/settings.json"
cp "$cli_home/.claude/settings.json" "$work/cli-settings.before"
run env HOME="$cli_home" bash "$installer" --claude-desktop --non-interactive --email dev@example.com >/dev/null 2>&1 || fail "install next to a Claude Code install failed"
cli_config="$cli_home/.weave-router/desktop-shim/config.json"
[ "$(jq -r '.router_base_url' "$cli_config")" = "http://127.0.0.1:9" ] || fail "Claude Code's endpoint not reused: $(jq -r '.router_base_url' "$cli_config")"
[ "$(jq -r '.router_key' "$cli_config")" = "rk_cli_test" ] || fail "Claude Code's router key not reused"
cmp -s "$cli_home/.claude/settings.json" "$work/cli-settings.before" || fail "Claude Code settings.json was touched"

# An explicit --base-url that matches the Claude Code install still reuses its key.
explicit_home="$work/explicit-home"
mkdir -p "$explicit_home/.claude"
jq -n '{env: {ANTHROPIC_BASE_URL: "http://127.0.0.1:9/", ANTHROPIC_CUSTOM_HEADERS: "X-Weave-Router-Key: rk_cli_explicit\nX-Weave-User-Email: dev@example.com"}}' >"$explicit_home/.claude/settings.json"
run env HOME="$explicit_home" bash "$installer" --claude-desktop --non-interactive --base-url http://127.0.0.1:9 --email dev@example.com >/dev/null 2>&1 || fail "install with a matching --base-url did not reuse the Claude Code key"
explicit_config="$explicit_home/.weave-router/desktop-shim/config.json"
[ "$(jq -r '.router_key' "$explicit_config")" = "rk_cli_explicit" ] || fail "matching --base-url did not reuse Claude Code's key"
[ "$(jq -r '.router_base_url' "$explicit_config")" = "http://127.0.0.1:9" ] || fail "matching --base-url changed the endpoint"

# The same works against a parked Claude Code install.
explicit_parked_home="$work/explicit-parked-home"
mkdir -p "$explicit_parked_home/.claude"
jq -n '{env: {ANTHROPIC_BASE_URL: "https://api.anthropic.com"}}' >"$explicit_parked_home/.claude/settings.json"
jq -n '{env: {ANTHROPIC_BASE_URL: "http://127.0.0.1:9", ANTHROPIC_CUSTOM_HEADERS: "X-Weave-Router-Key: rk_parked_explicit"}}' >"$explicit_parked_home/.claude/.weave-parked.json"
run env HOME="$explicit_parked_home" bash "$installer" --claude-desktop --non-interactive --base-url http://127.0.0.1:9/ --email dev@example.com >/dev/null 2>&1 || fail "matching --base-url next to a parked install failed"
[ "$(jq -r '.router_key' "$explicit_parked_home/.weave-router/desktop-shim/config.json")" = "rk_parked_explicit" ] || fail "matching --base-url did not reuse the parked key"

# A matching settings.json without a key falls through to the parked install's key.
explicit_keyless_home="$work/explicit-keyless-home"
mkdir -p "$explicit_keyless_home/.claude"
jq -n '{env: {ANTHROPIC_BASE_URL: "http://127.0.0.1:9"}}' >"$explicit_keyless_home/.claude/settings.json"
jq -n '{env: {ANTHROPIC_BASE_URL: "http://127.0.0.1:9", ANTHROPIC_CUSTOM_HEADERS: "X-Weave-Router-Key: rk_parked_keyless"}}' >"$explicit_keyless_home/.claude/.weave-parked.json"
run env HOME="$explicit_keyless_home" bash "$installer" --claude-desktop --non-interactive --base-url http://127.0.0.1:9 --email dev@example.com >/dev/null 2>&1 || fail "matching keyless settings.json stopped the parked key lookup"
[ "$(jq -r '.router_key' "$explicit_keyless_home/.weave-router/desktop-shim/config.json")" = "rk_parked_keyless" ] || fail "matching keyless settings.json hid the parked key"

# A matching keyless settings.json is not reported as a mismatch because a parked install points elsewhere.
matched_keyless_home="$work/matched-keyless-home"
mkdir -p "$matched_keyless_home/.claude"
jq -n '{env: {ANTHROPIC_BASE_URL: "http://127.0.0.1:9"}}' >"$matched_keyless_home/.claude/settings.json"
jq -n '{env: {ANTHROPIC_BASE_URL: "https://router-b.example.test", ANTHROPIC_CUSTOM_HEADERS: "X-Weave-Router-Key: rk_parked_elsewhere"}}' >"$matched_keyless_home/.claude/.weave-parked.json"
if out="$(run env HOME="$matched_keyless_home" bash "$installer" --claude-desktop --non-interactive --base-url http://127.0.0.1:9 --email dev@example.com 2>&1)"; then
  fail "install reused a parked key from a different endpoint"
fi
! grep -Fq "https://router-b.example.test" <<<"$out" || fail "matching keyless settings.json reported as an endpoint mismatch: $out"

# A --base-url naming a different router never receives the Claude Code key;
# the failure names both endpoints but never prints the key.
other_home="$work/other-home"
mkdir -p "$other_home/.claude"
jq -n '{env: {ANTHROPIC_BASE_URL: "https://router-a.example.test", ANTHROPIC_CUSTOM_HEADERS: "X-Weave-Router-Key: rk_secret_other\nX-Weave-User-Email: dev@example.com"}}' >"$other_home/.claude/settings.json"
: >"$events"
if out="$(run env HOME="$other_home" bash "$installer" --claude-desktop --non-interactive --base-url http://127.0.0.1:9 --email dev@example.com 2>&1)"; then
  fail "install against an unrelated --base-url reused the Claude Code key"
fi
[ ! -f "$other_home/.weave-router/desktop-shim/config.json" ] || fail "proxy config written for an unrelated endpoint"
grep -Fq "https://router-a.example.test" <<<"$out" || fail "endpoint mismatch not explained: $out"
grep -Fq "Drop --base-url" <<<"$out" || fail "no next step for the endpoint mismatch: $out"
! grep -Fq "rk_secret_other" <<<"$out" || fail "Claude Code key printed to output"
! grep -Fq "rk_secret_other" "$events" || fail "Claude Code key sent to an unrelated endpoint"

# --rotate-key still skips the Claude Code key even when the endpoint matches.
rotate_home="$work/rotate-home"
mkdir -p "$rotate_home/.claude"
cp "$explicit_home/.claude/settings.json" "$rotate_home/.claude/settings.json"
if run env HOME="$rotate_home" bash "$installer" --claude-desktop --non-interactive --rotate-key --base-url http://127.0.0.1:9 --email dev@example.com >/dev/null 2>&1; then
  fail "--rotate-key reused the Claude Code key"
fi

# After `off --claude`, the endpoint and key live in the parked sidecar.
parked_home="$work/parked-home"
mkdir -p "$parked_home/.claude"
jq -n '{env: {ANTHROPIC_BASE_URL: "https://api.anthropic.com"}}' >"$parked_home/.claude/settings.json"
jq -n '{env: {ANTHROPIC_BASE_URL: "http://127.0.0.1:9", ANTHROPIC_CUSTOM_HEADERS: "X-Weave-Router-Key: rk_parked_test"}}' >"$parked_home/.claude/.weave-parked.json"
run env HOME="$parked_home" bash "$installer" --claude-desktop --non-interactive --email dev@example.com >/dev/null 2>&1 || fail "install next to a parked Claude Code install failed"
parked_config="$parked_home/.weave-router/desktop-shim/config.json"
[ "$(jq -r '.router_base_url' "$parked_config")" = "http://127.0.0.1:9" ] || fail "parked Claude Code endpoint not reused: $(jq -r '.router_base_url' "$parked_config")"
[ "$(jq -r '.router_key' "$parked_config")" = "rk_parked_test" ] || fail "parked Claude Code router key not reused"

# An auto-proxy someone else set is left alone and the rule to add is printed.
reset_os
echo "'auto'" >"$state/mode"
printf 'http://corp.example/proxy.pac' >"$state/pac"
out="$(install_desktop 2>&1)" || fail "install next to a corporate PAC failed: $out"
[ "$(cat "$state/pac")" = "http://corp.example/proxy.pac" ] || fail "corporate PAC was replaced"
grep -Fq 'if (host === "api.anthropic.com") return "PROXY 127.0.0.1:47821";' <<<"$out" || fail "PAC rule not printed: $out"

# macOS: launchd agent, login-keychain trust, and the auto-proxy on enabled services.
reset_os
out="$(install_desktop env FAKE_UNAME=Darwin 2>&1)" || fail "macOS install failed: $out"
grep -Fq "password dialog" <<<"$out" || fail "--non-interactive macOS install did not warn about the trust dialog: $out"
grep -Fq "<string>ai.workweave.router-desktop-shim</string>" "$plist" || fail "launchd plist missing its label"
grep -Eq "^launchctl bootstrap gui/[0-9]+ $plist$" "$calls" || fail "launchd agent not bootstrapped: $(cat "$calls")"
grep -Fq "security add-trusted-cert -r trustRoot -k $home/Library/Keychains/login.keychain-db $shim_dir/ca.pem" "$calls" || fail "CA not trusted in the login keychain"
grep -Fq "sudo networksetup -setautoproxyurl Wi-Fi $pac_url" "$calls" || fail "auto-proxy not set on Wi-Fi: $(cat "$calls")"
! grep -Fq "Old VPN" "$calls" || fail "auto-proxy set on a disabled service"

# bootout returns before the old agent has exited, so a reinstall's first bootstraps can fail.
reset_os
out="$(install_desktop env FAKE_UNAME=Darwin FAKE_BOOTSTRAP_FAILURES=2 2>&1)" || fail "macOS reinstall failed while the old agent was still exiting: $out"
[ "$(grep -Ec "^launchctl bootstrap gui/[0-9]+ $plist$" "$calls")" -eq 3 ] || fail "bootstrap not retried: $(cat "$calls")"
reset_os
! install_desktop env FAKE_UNAME=Darwin FAKE_BOOTSTRAP_FAILURES=99 >/dev/null 2>&1 || fail "install succeeded although launchd never started the proxy"
[ "$(grep -Ec "^launchctl bootstrap gui/[0-9]+ $plist$" "$calls")" -eq 5 ] || fail "bootstrap retries not capped: $(cat "$calls")"

# launchd rejects a malformed plist, so a HOME containing & or < must still parse.
odd_home="$work/odd&<home"
mkdir -p "$odd_home"
run env HOME="$odd_home" FAKE_UNAME=Darwin WEAVE_ROUTER_KEY=rk_desktop_test bash "$installer" --claude-desktop --non-interactive \
  --base-url http://127.0.0.1:9 --email dev@example.com >/dev/null 2>&1 || fail "install under an odd HOME failed"
python3 -c 'import plistlib, sys; plistlib.load(open(sys.argv[1], "rb"))' \
  "$odd_home/Library/LaunchAgents/ai.workweave.router-desktop-shim.plist" || fail "plist with & and < in paths does not parse"

# An organization can supply its own certificate pair.
org_certs="$work/org-certs"
mkdir -p "$org_certs"
cp "$shim_dir/ca.pem" "$shim_dir/leaf.pem" "$shim_dir/leaf-key.pem" "$org_certs/"
printf '# org marker\n' >>"$org_certs/ca.pem"
install_desktop env WEAVE_DESKTOP_CERT_DIR="$org_certs" >/dev/null 2>&1 || fail "install with WEAVE_DESKTOP_CERT_DIR failed"
cmp -s "$org_certs/ca.pem" "$shim_dir/ca.pem" || fail "organization CA not used"

# Uninstall must leave another install's Desktop proxy and service files intact.
mkdir -p "$work/project"
run bash "$uninstaller" --scope project --dir "$work/project" >/dev/null 2>&1 || true
[ -f "$config" ] || fail "project-scope uninstall removed the Desktop proxy"
run bash "$uninstaller" --claude-desktop --dir "$work/project" >/dev/null 2>&1 || true
[ -f "$unit" ] || fail "--dir uninstall removed the systemd unit of another install"
[ -f "$plist" ] || fail "--dir uninstall removed the launchd plist of another install"

if run bash "$installer" off --claude-desktop --non-interactive >/dev/null 2>&1; then
  fail "off --claude-desktop should be rejected"
fi

# A cancelled keychain prompt keeps ca.pem and the config so a rerun can remove the CA.
out="$(run env FAKE_UNAME=Darwin FAKE_TRUST_REMOVAL_FAILS=1 bash "$uninstaller" --claude-desktop 2>&1)" || fail "macOS uninstall with a cancelled prompt failed: $out"
[ -f "$shim_dir/ca.pem" ] || fail "uninstall deleted the CA it could not untrust"
[ -f "$config" ] || fail "uninstall deleted the config a rerun needs"
sleep 0.3
[ ! -s "$events" ] || fail "an unfinished uninstall reported: $(cat "$events")"
grep -Fq "Rerun: npx @weave-os/router --uninstall --claude-desktop" <<<"$out" || fail "no rerun hint: $out"
install_desktop env FAKE_UNAME=Darwin >/dev/null 2>&1 || fail "macOS reinstall failed"

: >"$calls"
run env FAKE_UNAME=Darwin bash "$uninstaller" --claude-desktop >/dev/null 2>&1 || fail "macOS uninstall failed"
grep -Fq "security remove-trusted-cert $shim_dir/ca.pem" "$calls" || fail "keychain trust not removed"
grep -Fq "sudo networksetup -setautoproxystate Wi-Fi off" "$calls" || fail "auto-proxy not turned off"
grep -Eq "^launchctl bootout gui/[0-9]+/ai.workweave.router-desktop-shim$" "$calls" || fail "launchd agent not stopped"
[ ! -e "$shim_dir" ] || fail "proxy dir left behind"
[ ! -e "$plist" ] || fail "launchd plist left behind"
for _ in $(seq 1 50); do [ -s "$events" ] && break; sleep 0.1; done
[ "$(cat "$events")" = 'rk_desktop_test {"action":"uninstall","harness":"claude_desktop"}' ] || fail "uninstall not reported: $(cat "$events")"

# Linux uninstall reverts the GNOME auto-proxy, and a bare --uninstall finds the install.
reset_os
install_desktop env WEAVE_ROUTER_KEY=rk_desktop_test >/dev/null 2>&1 || fail "second install failed"
out="$(run bash "$uninstaller" 2>&1)" || fail "bare uninstall failed: $out"
grep -Fq "Claude Desktop" <<<"$out" || fail "bare uninstall did not report Claude Desktop: $out"
[ "$(cat "$state/mode")" = "'none'" ] || fail "GNOME proxy mode not reset"
grep -Fq "systemctl --user disable --now weave-router-desktop-shim.service" "$calls" || fail "systemd service not stopped"
[ ! -e "$shim_dir" ] || fail "bare uninstall left the proxy dir"
[ ! -e "$unit" ] || fail "systemd unit left behind"

echo "claude_desktop_install_test: ok"
