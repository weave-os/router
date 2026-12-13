#!/usr/bin/env bash
# Offline regressions for credential writes into Git-tracked or dotfiles paths.

set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
installer="$script_dir/../install.sh"
bash_bin="$(command -v bash)"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
work="$(cd "$work" && pwd -P)"
fake_bin="$work/bin"
mkdir -p "$fake_bin" "$work/cases"
cat >"$fake_bin/curl" <<'CURL'
#!/usr/bin/env bash
case "${!#}" in */validate|*/health) ;; *) exit 22 ;; esac
while [ "$#" -gt 0 ]; do
  case "$1" in
    -o) printf '{}\n' >"$2"; shift 2 ;;
    -w) printf '200'; shift 2 ;;
    *) shift ;;
  esac
done
CURL
chmod +x "$fake_bin/curl"
cat >"$fake_bin/opencode" <<'OPENCODE'
#!/usr/bin/env bash
[ "${1:-}" != --version ] || printf '2.0.0\n'
OPENCODE
chmod +x "$fake_bin/opencode"
test_path="$fake_bin:$PATH"
export GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null

fail() {
  echo "FAIL ($case_name): $*" >&2
  cat "$work/stdout" "$work/stderr" >&2
  exit 1
}

new_case() {
  case_name="$1"
  case_dir="$work/cases/$case_name"
  project="$case_dir/project"
  home="$case_dir/home"
  mkdir -p "$project" "$home"
  printf 'keep-ignored\n' >"$project/.gitignore"
  test_path="$fake_bin:$PATH"
}

run_install() {
  (cd "$project" && HOME="$home" PATH="$test_path" NO_COLOR=1 \
    XDG_CONFIG_HOME='' COPILOT_HOME='' WEAVE_ROUTER_KEY=rk_test_key \
    "$bash_bin" "$installer" --quiet --non-interactive --email - \
      --base-url http://127.0.0.1:9 "$@") >"$work/stdout" 2>"$work/stderr"
}

snapshot() {
  python3 - "$case_dir" <<'PY'
import hashlib
import pathlib
import sys

root = pathlib.Path(sys.argv[1])
for path in sorted(root.rglob('*')):
    if '.git' in path.relative_to(root).parts:
        continue
    print(path.relative_to(root), oct(path.lstat().st_mode), end=' ')
    if path.is_symlink():
        print(path.readlink())
    elif path.is_file():
        print(hashlib.sha256(path.read_bytes()).hexdigest())
    else:
        print()
PY
}

refuses() {
  local expected_path="$1" expected_reason="$2"
  shift 2
  snapshot >"$work/before"
  if run_install "$@"; then fail 'installer should have refused'; fi
  if grep -Fq rk_test_key "$work/stdout" "$work/stderr"; then
    echo "FAIL ($case_name): refusal printed the router key" >&2
    exit 1
  fi
  case "$expected_path" in
    .pi/agent/.weave_router_key) grep -Eq -- '\.pi/agent/(models\.json|\.weave_router_key)' "$work/stderr" ;;
    .claude/weave-beta.json) grep -Eq -- '\.claude/(settings|weave-beta)\.json' "$work/stderr" ;;
    *) grep -Fq -- "$expected_path" "$work/stderr" ;;
  esac || fail "missing relative path: $expected_path"
  grep -Fq -- "$expected_reason" "$work/stderr" || fail "missing reason: $expected_reason"
  if grep -Fq -- "$work/" "$work/stdout" "$work/stderr"; then fail 'refusal printed an absolute path'; fi
  snapshot >"$work/after"
  diff -u "$work/before" "$work/after" || fail 'refusal changed files or .gitignore'
}

track() {
  local root="$1" relative="$2"
  mkdir -p "$(dirname "$root/$relative")"
  if [ ! -f "$root/$relative" ]; then
    case "$relative" in
      *.json) printf '{}\n' ;;
      *) printf '\n' ;;
    esac >"$root/$relative"
  fi
  git -C "$root" add -f -- "$relative"
}

new_case nested-config-repo
git init -q "$project"
git init -q "$project/.codex"
track "$project/.codex" config.toml
refuses .codex/config.toml 'git rm --cached' --codex --scope project

new_case inherited-git-index
git init -q "$project"
track "$project" .codex/config.toml
GIT_INDEX_FILE="$case_dir/alternate-index" \
  refuses .codex/config.toml 'git rm --cached' --codex --dir "$project"

new_case inherited-git-pathspec
git init -q "$project"
track "$project" .codex/config.toml
GIT_LITERAL_PATHSPECS=1 \
  refuses .codex/config.toml 'git rm --cached' --codex --dir "$project"

new_case user-symlink-parent-with-linked-file
git init -q "$project"
mkdir -p "$home/.weave-router" "$case_dir/outside"
ln -s "$project" "$home/.weave-router/desktop-shim"
ln -s "$case_dir/outside/config.json" "$project/config.json"
refuses .weave-router/desktop-shim/config.json 'symlink' --claude-desktop --scope user

new_case user-symlink-newline
dotfiles="$case_dir/"$'dotfiles\n'
git init -q "$dotfiles"
ln -s "$dotfiles" "$home/.codex"
refuses .codex/config.toml 'symlink' --codex --scope user

new_case user-symlink-key-cache
git init -q "$project"
mkdir -p "$home/.weave"
ln -s "$project/router-keys" "$home/.weave/router-keys"
refuses .weave/router-keys 'symlink' --codex --scope user

for pair in 'codex:.codex/config.toml' 'claude:.claude/settings.local.json' \
  'opencode:opencode.json' 'pi:.pi/models.json' 'pi:.pi/.weave_router_key'; do
  target="${pair%%:*}"
  relative="${pair#*:}"
  new_case "project-$target-${relative##*/}"
  git init -q "$project"
  track "$project" "$relative"
  refuses "$relative" 'git rm --cached' "--$target" --scope project

  new_case "dir-$target-${relative##*/}"
  git init -q "$project"
  dir_relative="$relative"
  [ "$target" != claude ] || dir_relative=.claude/settings.json
  track "$project" "$dir_relative"
  refuses "$dir_relative" 'git rm --cached' "--$target" --dir "$project"
done

for pair in 'copilot:.copilot/providers.json' 'antigravity:.weave/antigravity/router_key' \
  'claude-desktop:.weave-router/desktop-shim/config.json'; do
  target="${pair%%:*}"
  relative="${pair#*:}"
  new_case "dir-$target-${relative##*/}"
  git init -q "$project"
  track "$project" "$relative"
  WEAVE_ROUTER_BETA_URL=http://127.0.0.1:10 \
    refuses "$relative" 'git rm --cached' "--$target" --dir "$project"
done

new_case setup-both
git init -q "$project"
track "$project" .codex/config.toml
refuses .codex/config.toml 'git rm --cached' setup --scope project

new_case nested-repo
git init -q "$project"
git init -q "$project/inner"
track "$project/inner" 'deep [dir]/.codex/config.toml'
refuses .codex/config.toml 'git rm --cached' --codex --dir "$project/inner/deep [dir]"

new_case project-symlink
git init -q "$project"
git init -q "$case_dir/dotfiles"
track "$case_dir/dotfiles" settings.local.json
ln -s "$case_dir/dotfiles" "$project/.claude"
refuses .claude/settings.local.json 'symlink' --claude --scope project

new_case git-fatal
mkdir -p "$case_dir/bin"
printf '%s\n' '#!/bin/sh' 'exit 128' >"$case_dir/bin/git"
chmod +x "$case_dir/bin/git"
test_path="$case_dir/bin:$test_path"
refuses .codex/config.toml 'Git index' --codex --dir "$project"

for marker in directory pointer; do
  new_case "git-missing-$marker"
  if [ "$marker" = directory ]; then
    git init -q "$project"
  else
    git init -q --separate-git-dir "$case_dir/gitdir" "$project"
  fi
  mkdir -p "$project/child" "$case_dir/no-git"
  for tool in bash dirname cat tr pwd readlink uname; do
    ln -s "$(type -P "$tool")" "$case_dir/no-git/$tool"
  done
  ln -s "$fake_bin/curl" "$case_dir/no-git/curl"
  test_path="$case_dir/no-git"
  refuses .codex/config.toml 'Git index' --codex --dir "$project/child"
done

for pair in 'claude:.claude/settings.json' 'codex:.codex/config.toml' \
  'opencode:.config/opencode/opencode.json' 'pi:.pi/agent/models.json' \
  'pi:.pi/agent/.weave_router_key' 'copilot:.copilot/providers.json' \
  'antigravity:.weave/antigravity/router_key' 'claude-desktop:.weave-router/desktop-shim/config.json' \
  'claude:.claude/weave-beta.json'; do
  target="${pair%%:*}"
  relative="${pair#*:}"
  for link in file parent dangling home; do
    new_case "user-$target-${relative##*/}-$link"
    dotfiles="$case_dir/dotfiles"
    git init -q "$dotfiles"
    parent="${relative%/*}"
    case "$link" in
      file|dangling)
        mkdir -p "$home/$parent"
        [ "$link" != file ] || track "$dotfiles" "config/${relative##*/}"
        ln -s "../../$(printf '%s' "$parent" | tr -cd '/' | sed 's|/|../|g')dotfiles/config/${relative##*/}" "$home/$relative"
        ;;
      parent)
        mkdir -p "$(dirname "$home/$parent")"
        track "$dotfiles" "config/${relative##*/}"
        ln -s "$dotfiles/config" "$home/$parent"
        ;;
      home)
        rmdir "$home"
        ln -s "$dotfiles" "$home"
        ;;
    esac
    WEAVE_ROUTER_BETA_URL=http://127.0.0.1:10 \
      refuses "$relative" 'symlink' "--$target" --scope user
  done
done

for target in claude codex opencode pi copilot antigravity claude-desktop; do
  case "$target" in
    claude) relative=.claude/settings.json ;;
    codex) relative=.codex/config.toml ;;
    opencode) relative=opencode.json ;;
    pi) relative=.pi/models.json ;;
    copilot) relative=.copilot/providers.json ;;
    antigravity) relative=.weave/antigravity/router_key ;;
    claude-desktop) relative=.weave-router/desktop-shim/config.json ;;
  esac
  for action in update --rotate-key on off; do
    case "$target:$action" in
      pi:on|pi:off|antigravity:on|antigravity:off|claude-desktop:on|claude-desktop:off|copilot:on|copilot:off) continue ;;
    esac
    new_case "dir-$target-$action"
    git init -q "$project"
    track "$project" "$relative"
    refuses "$relative" 'git rm --cached' "--$target" --dir "$project" "$action"
  done
done

new_case claude-parked
git init -q "$project"
run_install --claude --scope project || fail 'could not set up Claude for off'
track "$project" .claude/.weave-parked.json
rm "$project/.claude/.weave-parked.json"
refuses .claude/.weave-parked.json 'git rm --cached' --claude --scope project off

new_case user-claude-parked
git init -q "$project"
mkdir -p "$home/.claude"
ln -s "$project/parked.json" "$home/.claude/.weave-parked.json"
refuses .claude/.weave-parked.json 'symlink' --claude --scope user off

new_case dir-outside
run_install --codex --dir "$project" || fail 'outside a repo should succeed'
grep -Fq rk_test_key "$project/.codex/config.toml" || fail 'Codex key was not written'

new_case untracked-config
git init -q "$project"
track "$project" .claude/settings.json
mkdir -p "$project/.claude"
printf '{}\n' >"$project/.claude/settings.local.json"
run_install --claude --scope project || fail 'tracked shared settings should be allowed'
grep -Fq rk_test_key "$project/.claude/settings.local.json" || fail 'Claude key was not written'
if grep -Fq rk_test_key "$project/.claude/settings.json"; then fail 'shared settings got a key'; fi

new_case symlink-outside
mkdir "$case_dir/outside"
ln -s "$case_dir/outside" "$home/.codex"
run_install --codex --scope user || fail 'symlink outside a repo should succeed'
grep -Fq rk_test_key "$case_dir/outside/config.toml" || fail 'key was not written through allowed link'

new_case home-in-repo
git init -q "$home"
run_install --codex --scope user || fail 'ordinary HOME in a repo should succeed'
grep -Fq rk_test_key "$home/.codex/config.toml" || fail 'key was not written in ordinary HOME'

echo 'Installer credential safety regression tests passed'
