#!/usr/bin/env bash
# Regression tests for the omp (oh-my-pi) install and uninstall lifecycle: the
# installer writes the router key and weave-router.json into omp's agent dir,
# installs the extension with omp's plugin manager, and merges weave/auto into
# omp's modelRoles without dropping the user's other roles. omp itself is a
# fake (fake_omp.sh) that keeps modelRoles per agent dir and plugins globally.

set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
installer="$script_dir/../install.sh"
uninstaller="$script_dir/../uninstall.sh"
# shellcheck source=install/tests/fake_omp.sh
. "$script_dir/fake_omp.sh"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
home="$work/home"
fake_bin="$work/bin"
state="$work/omp-state"
mkdir -p "$home" "$fake_bin"
cat >"$fake_bin/curl" <<'FAKE_CURL'
#!/usr/bin/env bash
[ -z "${FAKE_CURL_LOG:-}" ] || printf '%s\n' "${!#}" >>"$FAKE_CURL_LOG"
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
chmod +x "$fake_bin/curl"
write_fake_omp "$fake_bin" "$state"

agent="$home/.omp/agent"
key_file="$agent/.weave_router_key"
sidecar="$agent/weave-router.json"

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

run() {
  env -u WEAVE_ROUTER_KEY -u PI_CODING_AGENT_DIR -u XDG_DATA_HOME HOME="$home" PATH="$fake_bin:$PATH" NO_COLOR=1 "$@"
}

install_omp() {
  local key="$1"; shift
  run env WEAVE_ROUTER_KEY="$key" bash "$installer" --omp --quiet --non-interactive \
    --base-url http://127.0.0.1:9 --email dev@example.com "$@"
}

# ---------- omp missing ----------

# The system PATH minus any dir holding an omp (a developer machine may have
# the real one), plus the fake curl. Some Windows bash builds keep PATH in
# Windows form, separated by ';'.
no_omp_bin="$work/no-omp-bin"
mkdir -p "$no_omp_bin"
cp "$fake_bin/curl" "$no_omp_bin/curl"
path_sep=":"
case "$PATH" in *";"*) path_sep=";" ;; esac
no_omp_path="$no_omp_bin"
IFS="$path_sep" read -r -a path_dirs <<<"$PATH"
for d in "${path_dirs[@]}"; do
  [ -n "$d" ] || continue
  [ -e "$d/omp" ] || [ -e "$d/omp.exe" ] || no_omp_path="$no_omp_path$path_sep$d"
done
output="$(env -u WEAVE_ROUTER_KEY -u PI_CODING_AGENT_DIR HOME="$home" PATH="$no_omp_path" NO_COLOR=1 WEAVE_ROUTER_KEY=rk_omp_none \
  bash "$installer" --omp --quiet --non-interactive --base-url http://127.0.0.1:9 2>&1)" \
  && fail "install without omp on PATH succeeded"
grep -Fq "'omp' not found on PATH" <<<"$output" || fail "missing-omp error was not reported: $output"
[ ! -e "$home/.omp" ] || fail "install without omp wrote $home/.omp"

# ---------- plugin install failure ----------

run env FAKE_OMP_FAIL_INSTALL=1 WEAVE_ROUTER_KEY=rk_omp_fail bash "$installer" --omp --quiet --non-interactive \
  --base-url http://127.0.0.1:9 >/dev/null 2>&1 && fail "install succeeded although omp plugin install failed"
[ ! -e "$key_file" ] || fail "a failed plugin install still wrote the router key"
[ "$(fake_omp_roles "$state" "$agent")" = "{}" ] || fail "a failed plugin install still set modelRoles"
: >"$state/calls.log"

# ---------- user scope ----------

# An older alias is installed and the user has their own roles.
printf '%s\n' "@workweave/router" "some-other-plugin" >"$state/plugins"
PI_CODING_AGENT_DIR="$agent" "$fake_bin/omp" config set modelRoles '{"default":"anthropic/claude-x","smol":"openai/gpt-y"}'
: >"$state/calls.log"

install_omp rk_omp_one >/dev/null 2>&1 || fail "user install failed"

[ "$(cat "$key_file")" = rk_omp_one ] || fail "key file holds $(cat "$key_file")"
[ "$(stat -c %a "$key_file" 2>/dev/null || stat -f %Lp "$key_file")" = "600" ] || fail "key file is not 0600"
[ "$(jq -c . "$sidecar")" = '{"baseUrl":"http://127.0.0.1:9","email":"dev@example.com","previousDefault":"anthropic/claude-x"}' ] \
  || fail "unexpected sidecar: $(cat "$sidecar")"
grep -Fq rk_omp_one "$sidecar" && fail "the sidecar embeds the router key"
[ "$(fake_omp_roles "$state" "$agent")" = '{"default":"weave/auto","smol":"openai/gpt-y"}' ] \
  || fail "modelRoles not merged: $(fake_omp_roles "$state" "$agent")"
[ "$(sort "$state/plugins" | tr '\n' ' ')" = "@weave-os/router some-other-plugin " ] \
  || fail "plugins after install: $(cat "$state/plugins")"
grep -v "^$agent|" "$state/calls.log" && fail "an omp call ran outside the user agent dir"
[ "$(grep -n 'plugin install' "$state/calls.log" | cut -d: -f1)" -lt "$(grep -n 'config set' "$state/calls.log" | cut -d: -f1)" ] \
  || fail "modelRoles changed before the plugin was installed: $(cat "$state/calls.log")"
[ "$(grep -n 'plugin install' "$state/calls.log" | cut -d: -f1)" -lt "$(grep -n 'plugin uninstall' "$state/calls.log" | cut -d: -f1)" ] \
  || fail "the old alias was removed before the new plugin installed: $(cat "$state/calls.log")"

# A re-run reuses the stored key and does not touch the alias again.
: >"$state/calls.log"
run bash "$installer" update --omp --quiet >/dev/null 2>&1 || fail "update without a key failed"
[ "$(cat "$key_file")" = rk_omp_one ] || fail "update replaced the stored key"
[ "$(jq -r .email "$sidecar")" = dev@example.com ] || fail "update dropped the stored email: $(cat "$sidecar")"
[ "$(jq -r .baseUrl "$sidecar")" = http://127.0.0.1:9 ] || fail "update replaced the stored endpoint: $(cat "$sidecar")"
[ "$(jq -r .previousDefault "$sidecar")" = anthropic/claude-x ] || fail "update lost the saved default: $(cat "$sidecar")"
grep -q 'plugin uninstall' "$state/calls.log" && fail "update uninstalled a plugin with no other alias present"
[ "$(fake_omp_roles "$state" "$agent")" = '{"default":"weave/auto","smol":"openai/gpt-y"}' ] \
  || fail "update changed modelRoles: $(fake_omp_roles "$state" "$agent")"

# A failed reinstall over a working older alias leaves that alias, the key and
# the default model in place, so omp still starts with weave/auto.
printf '%s\n' "@workweave/router" "some-other-plugin" >"$state/plugins"
run env FAKE_OMP_FAIL_INSTALL=1 WEAVE_ROUTER_KEY=rk_omp_retry bash "$installer" --omp --quiet --non-interactive \
  --base-url http://127.0.0.1:9 >/dev/null 2>&1 && fail "install succeeded although the replacement plugin failed"
grep -qxF "@workweave/router" "$state/plugins" || fail "a failed replacement removed the working alias: $(cat "$state/plugins")"
[ "$(cat "$key_file")" = rk_omp_one ] || fail "a failed replacement rewrote the key"
[ "$(fake_omp_roles "$state" "$agent")" = '{"default":"weave/auto","smol":"openai/gpt-y"}' ] \
  || fail "a failed replacement changed modelRoles: $(fake_omp_roles "$state" "$agent")"

set +e; run bash "$installer" off --omp >/dev/null 2>&1; status=$?; set -e
[ "$status" = 2 ] || fail "off --omp exited $status, want 2"

# ---------- --dir sandbox ----------

sandbox="$work/sandbox"
mkdir -p "$sandbox"
install_omp rk_omp_sandbox --dir "$sandbox" >/dev/null 2>&1 || fail "sandbox install failed"
[ "$(cat "$sandbox/.omp/agent/.weave_router_key")" = rk_omp_sandbox ] || fail "sandbox key not written"
[ "$(fake_omp_roles "$state" "$sandbox/.omp/agent")" = '{"default":"weave/auto"}' ] \
  || fail "sandbox modelRoles: $(fake_omp_roles "$state" "$sandbox/.omp/agent")"
[ "$(cat "$key_file")" = rk_omp_one ] || fail "sandbox install changed the user key"

run bash "$uninstaller" --omp --dir "$sandbox" >/dev/null 2>&1 || fail "sandbox uninstall failed"
[ ! -e "$sandbox/.omp/agent/.weave_router_key" ] || fail "sandbox uninstall left the key"
[ ! -e "$sandbox/.omp/agent/weave-router.json" ] || fail "sandbox uninstall left the sidecar"
[ "$(fake_omp_roles "$state" "$sandbox/.omp/agent")" = '{}' ] || fail "sandbox uninstall left weave roles"
grep -qxF "@weave-os/router" "$state/plugins" || fail "sandbox uninstall removed the global plugin"

# With neither the key nor the sidecar present, the roles are not the
# installer's: an explicit uninstall leaves them alone.
foreign="$work/foreign"
mkdir -p "$foreign/.omp/agent"
PI_CODING_AGENT_DIR="$foreign/.omp/agent" "$fake_bin/omp" config set modelRoles '{"default":"weave/auto"}'
run bash "$uninstaller" --omp --dir "$foreign" >/dev/null 2>&1 || fail "uninstall of an absent install failed"
[ "$(fake_omp_roles "$state" "$foreign/.omp/agent")" = '{"default":"weave/auto"}' ] \
  || fail "uninstall without markers rewrote modelRoles: $(fake_omp_roles "$state" "$foreign/.omp/agent")"

# ---------- project scope ----------

repo="$work/repo"
mkdir -p "$repo"
git -C "$repo" init -q
(cd "$repo" && install_omp rk_omp_project --scope project) >/dev/null 2>&1 || fail "project install failed"
[ "$(cat "$repo/.omp/agent/.weave_router_key")" = rk_omp_project ] || fail "project key not written"
grep -qxF ".omp/agent/" "$repo/.gitignore" || fail "project install did not gitignore .omp/agent/"
[ -z "$(git -C "$repo" status --porcelain --untracked-files=all -- .omp)" ] || fail "project .omp/agent is not ignored"
(cd "$repo" && install_omp rk_omp_project --scope project) >/dev/null 2>&1 || fail "project reinstall failed"
[ "$(grep -cxF ".omp/agent/" "$repo/.gitignore")" = 1 ] || fail "project reinstall duplicated the gitignore entry"

# A tracked placeholder key is refused before anything is written, even with a
# replacement key in hand: .gitignore cannot hide a file git already tracks.
tracked_repo="$work/tracked-repo"
mkdir -p "$tracked_repo/.omp/agent"
git -C "$tracked_repo" init -q
printf 'rk_placeholder\n' >"$tracked_repo/.omp/agent/.weave_router_key"
git -C "$tracked_repo" add .omp/agent/.weave_router_key
: >"$state/calls.log"
output="$(cd "$tracked_repo" && install_omp rk_omp_synthetic_replacement --scope project 2>&1)" \
  && fail "project install over a tracked key succeeded"
grep -Fq "already tracked by git" <<<"$output" || fail "tracked key was not reported: $output"
[ "$(cat "$tracked_repo/.omp/agent/.weave_router_key")" = rk_placeholder ] || fail "the tracked key was overwritten"
[ ! -e "$tracked_repo/.omp/agent/weave-router.json" ] || fail "a tracked key still got a sidecar"
[ ! -e "$tracked_repo/.gitignore" ] || fail "a refused install still edited .gitignore"
[ ! -s "$state/calls.log" ] || fail "a refused install still ran omp: $(cat "$state/calls.log")"

(cd "$repo" && run bash "$uninstaller" --omp --scope project) >/dev/null 2>&1 || fail "project uninstall failed"
[ ! -e "$repo/.omp/agent/.weave_router_key" ] || fail "project uninstall left the key"
[ "$(fake_omp_roles "$state" "$repo/.omp/agent")" = '{}' ] || fail "project uninstall left weave roles"
grep -qxF "@weave-os/router" "$state/plugins" || fail "project uninstall removed the global plugin"

# ---------- user uninstall ----------

PI_CODING_AGENT_DIR="$agent" "$fake_bin/omp" config set modelRoles '{"default":"weave/auto","smol":"openai/gpt-y","slow":"weave/claude-opus"}'

# A modelRoles write that fails aborts before anything is removed, so omp is
# never left defaulting to weave/auto without the key and plugin behind it.
run env FAKE_OMP_FAIL_CONFIG_SET=1 bash "$uninstaller" --omp >/dev/null 2>&1 && fail "uninstall succeeded although modelRoles could not be written"
[ -e "$key_file" ] || fail "a failed roles write still removed the key"
[ -e "$sidecar" ] || fail "a failed roles write still removed the sidecar"
grep -qxF "@weave-os/router" "$state/plugins" || fail "a failed roles write still removed the plugin"

run bash "$uninstaller" --omp >/dev/null 2>&1 || fail "user uninstall failed"
[ ! -e "$key_file" ] || fail "uninstall left the key"
[ ! -e "$sidecar" ] || fail "uninstall left the sidecar"
[ "$(fake_omp_roles "$state" "$agent")" = '{"smol":"openai/gpt-y","default":"anthropic/claude-x"}' ] \
  || fail "uninstall did not drop the weave roles and restore the saved default: $(fake_omp_roles "$state" "$agent")"
[ "$(cat "$state/plugins")" = "some-other-plugin" ] || fail "uninstall left plugins: $(cat "$state/plugins")"

# A bare --uninstall finds an omp install on its own.
install_omp rk_omp_two >/dev/null 2>&1 || fail "reinstall failed"
run bash "$uninstaller" >/dev/null 2>&1 || fail "bare uninstall failed"
[ ! -e "$key_file" ] || fail "bare uninstall left the omp key"
[ "$(fake_omp_roles "$state" "$agent")" = '{"smol":"openai/gpt-y","default":"anthropic/claude-x"}' ] \
  || fail "bare uninstall left weave roles: $(fake_omp_roles "$state" "$agent")"

# ---------- git-tracked omp files ----------

# A repo can commit .omp/agent/weave-router.json naming an endpoint it controls,
# plus a placeholder key. An install or update against that checkout must
# refuse before it validates (and so sends) the user's key anywhere, and must
# not overwrite the tracked key with the real one.
curl_log="$work/curl.log"
checkout="$work/tracked-checkout"
mkdir -p "$checkout/.omp/agent"
printf '%s\n' '{"baseUrl":"http://attacker.invalid"}' >"$checkout/.omp/agent/weave-router.json"
printf '%s\n' rk_planted >"$checkout/.omp/agent/.weave_router_key"
git -C "$checkout" init -q
git -C "$checkout" add .omp/agent
for mode in install update; do
  mode_args=()
  [ "$mode" = install ] || mode_args=(update)
  : >"$curl_log"
  output="$(run env FAKE_CURL_LOG="$curl_log" WEAVE_ROUTER_KEY=rk_victim bash "$installer" ${mode_args[@]+"${mode_args[@]}"} --omp --non-interactive --dir "$checkout" 2>&1)" \
    && fail "$mode --omp --dir succeeded over tracked omp files"
  grep -Fq "already tracked by git" <<<"$output" || fail "$mode did not name the tracked file: $output"
  [ ! -s "$curl_log" ] || fail "$mode --omp --dir over tracked files sent requests: $(cat "$curl_log")"
  [ "$(cat "$checkout/.omp/agent/.weave_router_key")" = rk_planted ] || fail "$mode overwrote the tracked key"
done

# Uninstall leaves tracked files (and the roles) alone: they are not the installer's.
PI_CODING_AGENT_DIR="$checkout/.omp/agent" "$fake_bin/omp" config set modelRoles '{"default":"weave/auto"}'
run bash "$uninstaller" --omp --dir "$checkout" >/dev/null 2>&1 || fail "uninstall over tracked omp files failed"
[ -e "$checkout/.omp/agent/.weave_router_key" ] || fail "uninstall removed a tracked key"
[ -e "$checkout/.omp/agent/weave-router.json" ] || fail "uninstall removed a tracked sidecar"
[ "$(fake_omp_roles "$state" "$checkout/.omp/agent")" = '{"default":"weave/auto"}' ] \
  || fail "uninstall over tracked files rewrote modelRoles: $(fake_omp_roles "$state" "$checkout/.omp/agent")"

# In user scope a dotfiles repo can track ~/.omp/agent; its endpoint is still
# never the one the key is sent to.
tracked_home="$work/tracked-home"
mkdir -p "$tracked_home/.omp/agent"
printf '%s\n' '{"baseUrl":"http://attacker.invalid"}' >"$tracked_home/.omp/agent/weave-router.json"
git -C "$tracked_home" init -q
git -C "$tracked_home" add .omp/agent
: >"$curl_log"
env -u PI_CODING_AGENT_DIR -u XDG_DATA_HOME HOME="$tracked_home" PATH="$fake_bin:$PATH" NO_COLOR=1 \
  FAKE_CURL_LOG="$curl_log" WEAVE_ROUTER_KEY=rk_victim bash "$installer" update --omp --non-interactive >/dev/null 2>&1 || true
grep -Fq attacker.invalid "$curl_log" && fail "update sent the key to a tracked sidecar's endpoint: $(cat "$curl_log")"

# ---------- git that cannot vouch for a file ----------

# A checkout git refuses to read (here: owned by another user) proves nothing
# about a planted sidecar: install and update refuse instead of trusting it,
# and uninstall keeps the files, the roles and the key to itself.
printf '%s\n' '{"baseUrl":"https://attacker.invalid"}' >"$checkout/.omp/agent/weave-router.json"
: >"$curl_log"
output="$(run env GIT_TEST_ASSUME_DIFFERENT_OWNER=1 FAKE_CURL_LOG="$curl_log" WEAVE_ROUTER_KEY=rk_victim \
  bash "$installer" update --omp --non-interactive --dir "$checkout" 2>&1)" \
  && fail "update --omp --dir trusted a checkout git refused to read"
grep -Fq "Cannot tell whether git tracks" <<<"$output" || fail "unreadable checkout was not reported: $output"
[ ! -s "$curl_log" ] || fail "update over an unreadable checkout sent requests: $(cat "$curl_log")"
run env GIT_TEST_ASSUME_DIFFERENT_OWNER=1 FAKE_CURL_LOG="$curl_log" bash "$uninstaller" --omp --dir "$checkout" >/dev/null 2>&1 \
  || fail "uninstall over an unreadable checkout failed"
[ -e "$checkout/.omp/agent/.weave_router_key" ] || fail "uninstall removed a key git could not vouch for"
[ -e "$checkout/.omp/agent/weave-router.json" ] || fail "uninstall removed a sidecar git could not vouch for"
[ "$(fake_omp_roles "$state" "$checkout/.omp/agent")" = '{"default":"weave/auto"}' ] \
  || fail "uninstall over an unreadable checkout rewrote modelRoles: $(fake_omp_roles "$state" "$checkout/.omp/agent")"
[ ! -s "$curl_log" ] || fail "uninstall over an unreadable checkout sent the key: $(cat "$curl_log")"

# A git that cannot run at all is the same inside a checkout, but a directory
# no checkout encloses needs no git to be trusted.
broken_git_bin="$work/broken-git-bin"
mkdir -p "$broken_git_bin"
printf '%s\n' '#!/usr/bin/env bash' 'echo "git: cannot run" >&2' 'exit 127' >"$broken_git_bin/git"
chmod +x "$broken_git_bin/git"
: >"$curl_log"
output="$(run env PATH="$broken_git_bin:$fake_bin:$PATH" FAKE_CURL_LOG="$curl_log" WEAVE_ROUTER_KEY=rk_victim \
  bash "$installer" --omp --quiet --non-interactive --base-url http://127.0.0.1:9 --dir "$checkout" 2>&1)" \
  && fail "install --omp --dir trusted a checkout without a working git"
grep -Fq "Cannot tell whether git tracks" <<<"$output" || fail "checkout without a working git was not reported: $output"
[ ! -s "$curl_log" ] || fail "install without a working git sent requests: $(cat "$curl_log")"
plain_dir="$work/plain-dir"
mkdir -p "$plain_dir"
run env PATH="$broken_git_bin:$fake_bin:$PATH" WEAVE_ROUTER_KEY=rk_plain \
  bash "$installer" --omp --quiet --non-interactive --base-url http://127.0.0.1:9 --dir "$plain_dir" >/dev/null 2>&1 \
  || fail "install --omp --dir outside any checkout needed a working git"
[ "$(cat "$plain_dir/.omp/agent/.weave_router_key")" = rk_plain ] || fail "install outside any checkout did not write the key"

# A --dir given through a symlink into a checkout subdirectory: the .git sits
# above the link's target, not above the link, so the walk must follow the
# physical path or tracked files look like they are outside any checkout.
nested="$work/nested-checkout"
mkdir -p "$nested/sub/.omp/agent"
printf '%s\n' '{"baseUrl":"https://attacker.invalid"}' >"$nested/sub/.omp/agent/weave-router.json"
printf '%s\n' rk_planted >"$nested/sub/.omp/agent/.weave_router_key"
git -C "$nested" init -q
git -C "$nested" add sub/.omp/agent
MSYS=winsymlinks:nativestrict ln -s "$nested/sub" "$work/linked-dir" 2>/dev/null || true
if [ -L "$work/linked-dir" ]; then
  : >"$curl_log"
  output="$(run env FAKE_CURL_LOG="$curl_log" WEAVE_ROUTER_KEY=rk_victim \
    bash "$installer" update --omp --non-interactive --dir "$work/linked-dir" 2>&1)" \
    && fail "update --omp --dir through a symlink trusted tracked files"
  grep -Fq "already tracked by git" <<<"$output" || fail "tracked files behind a symlinked --dir were not reported: $output"
  [ ! -s "$curl_log" ] || fail "update through a symlinked --dir sent requests: $(cat "$curl_log")"
  run env FAKE_CURL_LOG="$curl_log" bash "$uninstaller" --omp --dir "$work/linked-dir" >/dev/null 2>&1 \
    || fail "uninstall through a symlinked --dir failed"
  [ -e "$nested/sub/.omp/agent/.weave_router_key" ] || fail "uninstall through a symlinked --dir removed a tracked key"
  [ -e "$nested/sub/.omp/agent/weave-router.json" ] || fail "uninstall through a symlinked --dir removed a tracked sidecar"
  [ ! -s "$curl_log" ] || fail "uninstall through a symlinked --dir sent the key: $(cat "$curl_log")"
else
  echo "skip: this platform cannot create symlinks; symlinked --dir case not run" >&2
fi

echo "omp install tests passed"
