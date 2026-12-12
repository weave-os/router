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
  http://127.0.0.1:9/validate|http://127.0.0.1:9/health|https://router.weaveos.com/validate|https://router.weaveos.com/health|https://beta.router.workweave.ai/validate|https://beta.router.workweave.ai/health) ;;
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
cat >"$fake_bin/antigravity" <<'FAKE_APP'
#!/usr/bin/env bash
printf 'cloud_code_url=%s\nargs=%s\n' "${CLOUD_CODE_URL:-}" "$*"
FAKE_APP
cat >"$fake_bin/launchctl" <<FAKE_LAUNCHCTL
#!/usr/bin/env bash
printf '%s\\n' "\$*" >>"$work/launchctl.log"
[ "\$1" != getenv ] || cat "$work/session_cloud_code_url" 2>/dev/null
FAKE_LAUNCHCTL
linux_bin="$work/linux-bin"
mkdir -p "$linux_bin"
printf '%s\n' '#!/usr/bin/env bash' 'echo Linux' >"$linux_bin/uname"
chmod +x "$fake_bin/curl" "$fake_bin/agy" "$fake_bin/antigravity" "$fake_bin/launchctl" "$linux_bin/uname"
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
  env -u WEAVE_ROUTER_KEY -u XDG_DATA_HOME -u ZDOTDIR HOME="$home" PATH="$test_path" SHELL=/bin/zsh NO_COLOR=1 "$@"
}

path_marker='# Weave Router: run agy through the router (npx @weave-os/router --uninstall --antigravity removes it)'
# shellcheck disable=SC2016
path_export='export PATH="$HOME/.weave/bin:$PATH"'
# shellcheck disable=SC2016
agy_cli_path_line='export PATH="$HOME/.local/bin:$PATH"'
printf '%s\n' 'alias ll="ls -l"' '# Added by Antigravity CLI installer' "$agy_cli_path_line" >"$home/.zshrc"

install_with_key() {
  run env WEAVE_ROUTER_KEY="$1" bash "$installer" --antigravity --quiet --non-interactive \
    --base-url http://127.0.0.1:9 --email dev@example.com >/dev/null 2>&1
}

install_with_key rk_antigravity_one || fail "install failed"

[ -x "$launcher" ] || fail "launcher is not executable"
[ "$(tail -n 2 "$home/.zshrc")" = "$(printf '%s\n%s' "$path_marker" "$path_export")" ] \
  || fail "install did not put ~/.weave/bin last in .zshrc: $(cat "$home/.zshrc")"
[ "$(head -n 3 "$home/.zshrc")" = "$(printf '%s\n' 'alias ll="ls -l"' '# Added by Antigravity CLI installer' "$agy_cli_path_line")" ] \
  || fail "install changed the existing .zshrc lines: $(cat "$home/.zshrc")"
[ ! -e "$home/.bashrc" ] || fail "a zsh install wrote .bashrc"
printf '%s\n' "$agy_cli_path_line" >>"$home/.zshrc"
[ "$(stat -c %a "$key_file" 2>/dev/null || stat -f %Lp "$key_file")" = "600" ] || fail "key file is not 0600"
[ "$(cat "$settings")" = '{"theme":"dark"}' ] || fail "settings.json was modified"
grep -Fq rk_antigravity_one "$launcher" && fail "launcher embeds the router key"

output="$(HOME="$home" PATH="$home/.weave/bin:$test_path" agy --print hi)"
[ "$output" = "$(printf 'key=rk_antigravity_one\nbase=http://127.0.0.1:9/antigravity\nargs=--settings {"modelProvider":"gemini"} --print hi')" ] \
  || fail "launcher did not exec the real agy with router env: $output"

app_launcher="$home/.weave/bin/antigravity-app"
if [ "$(uname -s)" = "Darwin" ]; then
  app_entry="$home/Library/LaunchAgents/ai.workweave.router-antigravity-app.plist"
  grep -Fq "<string>$app_launcher</string><string>--env-only</string>" "$app_entry" || fail "LaunchAgent does not run the App launcher"
else
  app_entry="$home/.local/share/applications/weave-antigravity.desktop"
  grep -Fxq "Exec=\"$app_launcher\" %U" "$app_entry" || fail "desktop entry does not start the App launcher"
fi
grep -Fq rk_antigravity_one "$app_launcher" && fail "App launcher embeds the router key"
output="$(HOME="$home" PATH="$linux_bin:$test_path" "$app_launcher" --new-window)"
[ "$output" = "$(printf 'cloud_code_url=http://127.0.0.1:9/antigravity/k/rk_antigravity_one\nargs=--new-window')" ] \
  || fail "App launcher did not start the App with the router Cloud Code URL: $output"

mac_bin="$work/mac-bin"
mkdir -p "$mac_bin"
printf '%s\n' '#!/usr/bin/env bash' 'echo Darwin' >"$mac_bin/uname"
chmod +x "$mac_bin/uname"
HOME="$home" PATH="$mac_bin:$test_path" "$app_launcher" --env-only || fail "macOS App launcher failed"
grep -Fxq "setenv CLOUD_CODE_URL http://127.0.0.1:9/antigravity/k/rk_antigravity_one" "$work/launchctl.log" \
  || fail "macOS App launcher did not set CLOUD_CODE_URL: $(cat "$work/launchctl.log")"

mv "$app_launcher" "$work/antigravity-app.owned"
printf '%s\n' '#!/usr/bin/env bash' >"$app_launcher"
install_with_key rk_antigravity_unowned && fail "install overwrote a user-owned App launcher"
[ "$(cat "$key_file")" = rk_antigravity_one ] || fail "install rotated the key before refusing the user-owned App launcher"
mv "$work/antigravity-app.owned" "$app_launcher"
mv "$app_entry" "$work/app-entry.owned"
ln -s "$work/app-entry.owned" "$app_entry"
install_with_key rk_antigravity_symlink && fail "install followed a symlinked App entry"
[ "$(cat "$key_file")" = rk_antigravity_one ] || fail "install rotated the key before refusing the symlinked App entry"
rm "$app_entry"
mv "$work/app-entry.owned" "$app_entry"

install_with_key rk_antigravity_two || fail "reinstall failed"
[ "$(grep -Fxc "$path_marker" "$home/.zshrc")" = 1 ] || fail "reinstall duplicated the PATH line: $(cat "$home/.zshrc")"
[ "$(tail -n 2 "$home/.zshrc")" = "$(printf '%s\n%s' "$path_marker" "$path_export")" ] \
  || fail "reinstall did not move the PATH line after a later Antigravity CLI line: $(cat "$home/.zshrc")"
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
[ ! -e "$app_launcher" ] || fail "uninstall left the App launcher"
[ ! -e "$app_entry" ] || fail "uninstall left the desktop entry"
grep -Fq "$path_marker" "$home/.zshrc" && fail "uninstall left the PATH line in .zshrc"
[ "$(cat "$home/.zshrc")" = "$(printf '%s\n' 'alias ll="ls -l"' '# Added by Antigravity CLI installer' "$agy_cli_path_line" "$agy_cli_path_line")" ] \
  || fail "uninstall changed other .zshrc lines: $(cat "$home/.zshrc")"

printf '%s\n' '[ -f ~/.bashrc ] && . ~/.bashrc' >"$home/.profile"
env -u WEAVE_ROUTER_KEY -u XDG_DATA_HOME HOME="$home" PATH="$mac_bin:$test_path" SHELL=/bin/bash NO_COLOR=1 \
  WEAVE_ROUTER_KEY=rk_antigravity_bash bash "$installer" --antigravity --quiet --non-interactive \
  --base-url http://127.0.0.1:9 --email dev@example.com >/dev/null 2>&1 || fail "macOS bash install failed"
for rc in "$home/.bashrc" "$home/.profile"; do
  [ "$(tail -n 1 "$rc")" = "$path_export" ] || fail "macOS bash install did not put ~/.weave/bin on PATH in $rc"
done
[ ! -e "$home/.bash_profile" ] || fail "macOS bash install created .bash_profile, hiding .profile"
# shellcheck disable=SC2016
resolved_agy="$(env -i HOME="$home" PATH="$test_path" bash --norc --noprofile -c '. "$HOME/.bashrc"; type -P agy')"
[ "$resolved_agy" = "$launcher" ] || fail "a new bash shell does not resolve agy to the launcher: $resolved_agy"
env -u WEAVE_ROUTER_KEY HOME="$home" PATH="$mac_bin:$test_path" NO_COLOR=1 \
  bash "$uninstaller" --antigravity >/dev/null 2>&1 || fail "macOS bash uninstall failed"
[ "$(cat "$home/.profile")" = '[ -f ~/.bashrc ] && . ~/.bashrc' ] || fail "uninstall left .profile changed: $(cat "$home/.profile")"
[ -s "$home/.bashrc" ] && fail "uninstall left lines in a .bashrc it created: $(cat "$home/.bashrc")"
printf '%s\n' '[ -f ~/.bashrc ] && . ~/.bashrc' "$agy_cli_path_line" >"$home/.profile"
env -u WEAVE_ROUTER_KEY -u XDG_DATA_HOME HOME="$home" PATH="$test_path" SHELL=/bin/bash NO_COLOR=1 \
  WEAVE_ROUTER_KEY=rk_antigravity_linux_bash bash "$installer" --antigravity --quiet --non-interactive \
  --base-url http://127.0.0.1:9 --email dev@example.com >/dev/null 2>&1 || fail "Linux bash install failed"
[ "$(tail -n 1 "$home/.profile")" = "$path_export" ] || fail "Linux bash install left ~/.local/bin ahead in .profile"
env -u WEAVE_ROUTER_KEY HOME="$home" PATH="$test_path" NO_COLOR=1 \
  bash "$uninstaller" --antigravity >/dev/null 2>&1 || fail "Linux bash uninstall failed"
rm -f "$home/.profile" "$home/.bashrc"
env -u WEAVE_ROUTER_KEY -u XDG_DATA_HOME HOME="$home" PATH="$test_path" SHELL=/bin/bash NO_COLOR=1 \
  WEAVE_ROUTER_KEY=rk_antigravity_linux_bash bash "$installer" --antigravity --quiet --non-interactive \
  --base-url http://127.0.0.1:9 --email dev@example.com >/dev/null 2>&1 || fail "bash install without a profile failed"
[ ! -e "$home/.bash_profile" ] || fail "bash install created .bash_profile, which would skip .bashrc in login shells"
env -u WEAVE_ROUTER_KEY HOME="$home" PATH="$test_path" NO_COLOR=1 \
  bash "$uninstaller" --antigravity >/dev/null 2>&1 || fail "bash uninstall without a profile failed"

# root reads a mode-200 file anyway.
if [ "$(id -u)" -ne 0 ]; then
  cp "$home/.zshrc" "$work/zshrc.unreadable-before"
  chmod 200 "$home/.zshrc"
  run env WEAVE_ROUTER_KEY=rk_antigravity_unreadable bash "$installer" --antigravity --quiet --non-interactive --base-url http://127.0.0.1:9 --email dev@example.com \
    >"$work/unreadable.log" 2>&1 || fail "install with an unreadable .zshrc failed: $(tail -5 "$work/unreadable.log")"
  grep -Fq "Could not read $home/.zshrc" "$work/unreadable.log" || fail "install did not warn about the unreadable .zshrc: $(cat "$work/unreadable.log")"
  chmod 600 "$home/.zshrc"
  cmp -s "$home/.zshrc" "$work/zshrc.unreadable-before" || fail "install rewrote an unreadable .zshrc: $(cat "$home/.zshrc")"
  run bash "$uninstaller" --antigravity >/dev/null 2>&1 || fail "uninstall after the unreadable .zshrc install failed"
fi

cp "$home/.zshrc" "$work/zshrc.before-sandbox"

sandbox="$work/sandbox"
mkdir -p "$sandbox"
run env WEAVE_ROUTER_KEY=rk_antigravity_sandbox bash "$installer" --antigravity --quiet --non-interactive \
  --dir "$sandbox" --base-url http://127.0.0.1:9 --email dev@example.com >/dev/null 2>&1 || fail "sandbox install failed"
[ -x "$sandbox/.weave/bin/antigravity-app" ] || fail "sandbox install skipped the App launcher"
[ ! -e "$app_entry" ] || fail "sandbox install replaced the user App entry"
run bash "$uninstaller" --antigravity --dir "$sandbox" >/dev/null 2>&1 || fail "sandbox uninstall failed"
[ ! -e "$sandbox/.weave/bin/antigravity-app" ] || fail "sandbox uninstall left the App launcher"
cmp -s "$home/.zshrc" "$work/zshrc.before-sandbox" || fail "sandbox install changed the user .zshrc"

printf '%s\n' '#!/usr/bin/env bash' 'echo mine' >"$launcher"
chmod +x "$launcher"
install_with_key rk_antigravity_three && fail "install overwrote a user-owned launcher"
[ "$(sed -n 2p "$launcher")" = "echo mine" ] || fail "user-owned launcher changed"
run bash "$uninstaller" --antigravity >/dev/null 2>&1 || fail "uninstall with a user-owned launcher failed"
[ -e "$launcher" ] || fail "uninstall removed a user-owned launcher"

run bash "$installer" --antigravity --scope project --non-interactive >/dev/null 2>&1 \
  && fail "--scope project was accepted"

uninstall_on_macos_with_session_url() {
  rm -f "$launcher"
  install_with_key rk_antigravity_mac || fail "reinstall before macOS uninstall failed"
  printf '%s\n' "$1" >"$work/session_cloud_code_url"
  : >"$work/launchctl.log"
  env -u WEAVE_ROUTER_KEY HOME="$home" PATH="$mac_bin:$test_path" NO_COLOR=1 \
    bash "$uninstaller" --antigravity >/dev/null 2>&1 || fail "macOS uninstall failed"
}
uninstall_on_macos_with_session_url http://127.0.0.1:9/antigravity/k/rk_antigravity_mac
grep -Fxq "unsetenv CLOUD_CODE_URL" "$work/launchctl.log" \
  || fail "macOS uninstall left the installer's CLOUD_CODE_URL without a LaunchAgent: $(cat "$work/launchctl.log")"
uninstall_on_macos_with_session_url https://other.example/antigravity/k/rk_other
grep -Fq "unsetenv" "$work/launchctl.log" && fail "macOS uninstall cleared a CLOUD_CODE_URL it did not set"
uninstall_sandbox_on_macos_with_session_url() {
  run env WEAVE_ROUTER_KEY="$1" bash "$installer" --antigravity --quiet --non-interactive \
    --dir "$sandbox" --base-url http://127.0.0.1:9 --email dev@example.com >/dev/null 2>&1 || fail "sandbox reinstall failed"
  printf '%s\n' http://127.0.0.1:9/antigravity/k/"$1" >"$work/session_cloud_code_url"
  : >"$work/launchctl.log"
  env -u WEAVE_ROUTER_KEY HOME="$home" PATH="$mac_bin:$test_path" NO_COLOR=1 \
    bash "$uninstaller" --antigravity --dir "$sandbox" >/dev/null 2>&1 || fail "macOS sandbox uninstall failed"
}
uninstall_sandbox_on_macos_with_session_url rk_antigravity_sandbox_mac
grep -Fxq "unsetenv CLOUD_CODE_URL" "$work/launchctl.log" \
  || fail "macOS sandbox uninstall left the sandbox launcher's CLOUD_CODE_URL: $(cat "$work/launchctl.log")"
install_with_key rk_antigravity_shared || fail "reinstall before shared-key sandbox uninstall failed"
uninstall_sandbox_on_macos_with_session_url rk_antigravity_shared
grep -Fq "unsetenv" "$work/launchctl.log" && fail "macOS sandbox uninstall cleared the user install's CLOUD_CODE_URL"
uninstall_sandbox_on_macos_with_session_url rk_antigravity_sandbox_other
grep -Fxq "setenv CLOUD_CODE_URL http://127.0.0.1:9/antigravity/k/rk_antigravity_shared" "$work/launchctl.log" \
  || fail "macOS sandbox uninstall did not restore the user install's CLOUD_CODE_URL: $(cat "$work/launchctl.log")"
# Pre-flight: with no real agy on PATH — only the Weave launcher itself, which a
# plain `command -v agy` would mistake for the CLI — install must warn loudly
# (pre-flight and again at the end) instead of exiting cleanly and leaving agy
# on Google OAuth. It still writes the launcher: a just-installed agy may be
# absent from this shell's PATH until the next terminal, so failing here would
# be a false negative.
noagy_bin="$work/noagy-bin"
mkdir -p "$noagy_bin"
cp "$fake_bin/curl" "$noagy_bin/curl"
chmod +x "$noagy_bin/curl"
noagy_output="$(env -u XDG_DATA_HOME HOME="$home" PATH="$home/.weave/bin:$noagy_bin:/usr/bin:/bin" NO_COLOR=1 \
  WEAVE_ROUTER_KEY=rk_antigravity_noagy bash "$installer" --antigravity --quiet --non-interactive \
  --base-url http://127.0.0.1:9 --email dev@example.com 2>&1)" \
  || fail "install without a real agy on PATH failed instead of warning and continuing"
grep -Fq "'agy' not found on PATH in this shell" <<<"$noagy_output" \
  || fail "install without agy did not warn at pre-flight: $noagy_output"
grep -Fq "'agy' was not on PATH when this installer ran" <<<"$noagy_output" \
  || fail "install without agy did not warn again at the end: $noagy_output"
[ "$(cat "$key_file")" = rk_antigravity_noagy ] \
  || fail "install without agy did not write the key file"
grep -Fxq "endpoint='http://127.0.0.1:9/antigravity'" "$launcher" \
  || fail "install without agy did not write the launcher"

# The pre-flight PATH scan must not glob-expand entries: a real agy under a
# directory whose name contains glob characters is still found (the sibling
# glob1/ dir is what an unquoted expansion would match instead).
mkdir -p "$work/glob[1]" "$work/glob1"
cp "$fake_bin/agy" "$work/glob[1]/agy"
chmod +x "$work/glob[1]/agy"
env -u XDG_DATA_HOME HOME="$home" PATH="$work/glob[1]:$noagy_bin:/usr/bin:/bin" NO_COLOR=1 \
  WEAVE_ROUTER_KEY=rk_antigravity_glob bash "$installer" --antigravity --quiet --non-interactive \
  --base-url http://127.0.0.1:9 --email dev@example.com >/dev/null 2>&1 \
  || fail "install missed agy in a PATH entry containing glob characters"

# Hosted base: the carrier segment rides under /v1beta, because the hosted
# edge forwards only /v1beta/* to the backend (#3057). The loopback installs
# above keep the bare prefix, which older self-hosted backends already strip.
run env WEAVE_ROUTER_KEY=rk_antigravity_hosted bash "$installer" --antigravity --quiet --non-interactive \
  --base-url https://router.weaveos.com --email dev@example.com >/dev/null 2>&1 \
  || fail "hosted install failed"
grep -Fxq "endpoint='https://router.weaveos.com/v1beta/antigravity'" "$launcher" \
  || fail "hosted install did not write the v1beta carrier endpoint"

# The beta hosted origin gets the carrier too, like the other hosted origins.
run env WEAVE_ROUTER_KEY=rk_antigravity_beta bash "$installer" --antigravity --quiet --non-interactive \
  --base-url https://beta.router.workweave.ai --email dev@example.com >/dev/null 2>&1 \
  || fail "beta hosted install failed"
grep -Fxq "endpoint='https://beta.router.workweave.ai/v1beta/antigravity'" "$launcher" \
  || fail "beta hosted install did not write the v1beta carrier endpoint"

echo "antigravity install tests passed"
