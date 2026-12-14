#!/usr/bin/env bash
#
# Packaging coverage: the published tarball must be self-contained.
#
# `npm pack` runs the prepack copy step, so these tests assert against the real
# tarball and drive the actual npx entrypoint rather than grepping the scripts.
# A registry entry whose adapter never gets packaged would install fine from a
# git checkout and fail only for users installing from npm.

# Every `ls` here lists installer-created names in a temp dir this test just
# built, so find(1) buys nothing. File-scoped: a directive only applies
# file-wide when it precedes the first command.
# shellcheck disable=SC2012,SC2035
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
install_dir="$script_dir/.."
npm_dir="$install_dir/npm"
# shellcheck disable=SC1091
. "$install_dir/registry.sh"

command -v npm >/dev/null 2>&1 || { echo "npm is required for the packaging tests" >&2; exit 1; }

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

pass=0
fail=0
ok() { printf '  ok   %s\n' "$1"; pass=$((pass + 1)); }
no() { printf '  FAIL %s\n         expected: %s\n         actual:   %s\n' "$1" "$2" "$3"; fail=$((fail + 1)); }
check() { if [ "$2" = "$3" ]; then ok "$1"; else no "$1" "$2" "$3"; fi; }

# The prepack hook (copy-installer.js) and version.js scrub GIT_DIR,
# GIT_WORK_TREE, GIT_CEILING_DIRECTORIES and friends so an inherited value (a git
# hook, a linked worktree) cannot point git at an unrelated checkout. Derive the
# expected stamp the same way, or this test disagrees with what the tarball
# actually stamps.
source_git() {
  env -u GIT_DIR -u GIT_WORK_TREE -u GIT_INDEX_FILE -u GIT_OBJECT_DIRECTORY \
    -u GIT_COMMON_DIR -u GIT_ALTERNATE_OBJECT_DIRECTORIES -u GIT_CEILING_DIRECTORIES \
    git "$@" 2>/dev/null
}

printf 'packaging\n'

node --test "$npm_dir/version.test.js" "$npm_dir/windows.test.js" "$npm_dir/vscode.test.js" "$npm_dir/copilot-app.test.js"

tarball="$(cd "$npm_dir" && npm pack --pack-destination "$work" 2>/dev/null | tail -1)"
[ -f "$work/$tarball" ] || { echo "npm pack produced no tarball" >&2; exit 1; }
pkg="$work/extracted"
mkdir -p "$pkg"
tar -xzf "$work/$tarball" -C "$pkg"
root="$pkg/package"

# The registry itself must ship: install.sh sources it at runtime, so a tarball
# without it is an installer that cannot resolve a single directive.
for asset in registry.sh directives.tsv install.sh uninstall.sh cc-statusline.sh codex-status.sh bin.js version.js windows.js vscode.js copilot-app.js; do
  if [ -f "$root/$asset" ]; then ok "the tarball ships $asset"; else no "the tarball ships $asset" "present" "missing"; fi
done

# `--version` must report the revision the pack actually came from, so derive
# the expected stamp from the source checkout's HEAD rather than the tarball's
# own build-info.json — otherwise a stale writer and its reader could agree on
# the wrong commit and still pass. Mirror version.js's omit-empty rule: the
# parenthetical appears only when both fields are present, never as `( )`.
if [ -f "$root/build-info.json" ]; then
  ok "the tarball ships build-info.json"
else
  no "the tarball ships build-info.json" "present" "missing"
fi
packed_version="$(node -p "require('$root/package.json').version")"
expected="@weave-os/router $packed_version"
# The prepack hook only stamps when git tracks the installer at its canonical
# path, so mirror that ownership guard: an enclosing host repo that does not own
# install/npm/package.json must not be read as the packed revision.
if [ "$(source_git -C "$npm_dir" ls-files --error-unmatch --full-name -- package.json)" = "install/npm/package.json" ]; then
  pack_commit="$(source_git -C "$npm_dir" rev-parse --short HEAD || true)"
  pack_date="$(source_git -C "$npm_dir" show -s --format=%cs HEAD || true)"
  [ -n "$pack_commit" ] && [ -n "$pack_date" ] && expected="$expected ($pack_commit $pack_date)"
fi
check "the packed entrypoint reports the source revision when known" \
  "$expected" "$(node "$root/bin.js" --version)"

# Every registry-declared adapter is packaged, and nothing is packaged that the
# registry does not declare. This is the check that keeps the two in lockstep.
check "the canonical package name is published" "@weave-os/router" \
  "$(node -p 'require(process.argv[1]).name' "$root/package.json")"

check "the package declares Apache-2.0" "Apache-2.0" \
  "$(node -p 'require(process.argv[1]).license' "$root/package.json")"
for asset in LICENSE NOTICE; do
  if cmp -s "$install_dir/../$asset" "$root/$asset"; then
    ok "the tarball ships the canonical $asset"
  else
    no "the tarball ships the canonical $asset" "identical to repository root" "missing or different"
  fi
done

missing=""
while IFS= read -r name; do
  [ -f "$root/commands/$name.md" ] || missing="$missing $name"
done < <(weave_registry_names claude)
check "every Claude directive's command file is packaged" "" "$missing"

missing=""
while IFS= read -r name; do
  [ -f "$root/commands/$name.md" ] || missing="$missing $name"
done < <(weave_registry_names opencode)
check "every opencode directive's command file is packaged" "" "$missing"

missing=""
while IFS= read -r name; do
  [ -f "$root/codex-skills/$name/SKILL.md" ] || missing="$missing $name"
done < <(weave_registry_skill_names codex)
check "every Codex prompt directive's skill is packaged" "" "$missing"

orphans=""
for f in "$root"/commands/*.md; do
  name="$(basename "$f" .md)"
  weave_registry_canonical_for "$name" >/dev/null || orphans="$orphans $name"
done
check "no packaged command lacks a registry entry" "" "$orphans"

orphans=""
for d in "$root"/codex-skills/*/; do
  name="$(basename "$d")"
  weave_registry_canonical_for "$name" >/dev/null || orphans="$orphans $name"
done
check "no packaged Codex skill lacks a registry entry" "" "$orphans"

missing=""
for rel in SKILL.md scripts/pin-coordinator.sh agents/build-researcher.md agents/build-implementer.md \
  agents/build-verifier.md agents/build-reviewer.md; do
  [ -f "$root/skills/build/$rel" ] || missing="$missing $rel"
done
check "the build skill tree is packaged" "" "$missing"

# Pi adapters travel through the existing pi.skills bundle path, not the
# installer, so assert the manifest still points at them.
check "the package still declares its pi extension" "./pi-router/src/index.ts" \
  "$(node -e 'process.stdout.write(require(process.argv[1]).pi.extensions[0])' "$root/package.json")"
check "the package still declares its pi skills bundle" "./pi-router/skills" \
  "$(node -e 'process.stdout.write(require(process.argv[1]).pi.skills[0])' "$root/package.json")"

# ---------- the real entrypoint ----------

printf '\nentrypoint\n'

home="$work/home"; mkdir -p "$home/bin"
printf '%s\n' '#!/usr/bin/env bash' 'exit 22' >"$home/bin/curl"
chmod +x "$home/bin/curl"

browser_log="$work/browser.log"
browser_opener="xdg-open"
case "$(uname -s)" in
  Darwin) browser_opener="open" ;;
esac
printf '%s\n' '#!/usr/bin/env bash' 'printf "%s\\n" "$@" >"'"$browser_log"'"' >"$home/bin/$browser_opener"
chmod +x "$home/bin/$browser_opener"
# shellcheck disable=SC2016 # Preserve the stub's literal $1 for its execution.
printf '%s\n' '#!/usr/bin/env bash' 'if [ "${1:-}" = "--version" ]; then echo "2.0.18"; fi' >"$home/bin/opencode"
chmod +x "$home/bin/opencode"

entrypoint_output="$(HOME="$home" PATH="$home/bin:$PATH" NO_COLOR=1 \
  node "$root/bin.js" 2>&1)"
check "the canonical no-argument entrypoint opens the hosted start page" \
  "https://app.weaveos.com/start" "$(cat "$browser_log" 2>/dev/null || true)"
check "the no-argument entrypoint says which page it opened" "yes" \
  "$(grep -Fq 'opening https://app.weaveos.com/start' <<<"$entrypoint_output" && echo yes || echo no)"

WEAVE_ROUTER_URL="" NODE_PATH="$npm_dir/node_modules" \
  node "$root/bin.js" --copilot --vscode --profile-dir "$work/vscode-profile" >/dev/null
check "the packed entrypoint installs the VS Code Custom Endpoint model" \
  "https://router.weaveos.com/v1/messages" \
  "$(jq -r '.[0].models[0].url' "$work/vscode-profile/chatLanguageModels.json")"

# Drive bin.js exactly as `npx @weave-os/router` does. A tarball missing any
# runtime asset fails here even though every string assertion above passed.
HOME="$home" PATH="$home/bin:$PATH" WEAVE_ROUTER_KEY="rk_test_key" NO_COLOR=1 \
  node "$root/bin.js" --codex --scope user --quiet --base-url http://127.0.0.1:9 >/dev/null 2>&1 || true

installed="$(cd "$home/.codex/skills" 2>/dev/null && ls -d */ 2>/dev/null | tr -d '/' | grep -vx build | sort | tr '\n' ' ' | sed 's/ $//')"
check "the packed entrypoint installs every Codex skill" \
  "disable-routing fm force-model force-parent list-models rf router-feedback router-models router-off router-on router-session router-status ufm unforce-model" "$installed"

mkdir -p "$work/packed-opencode/.weave"
printf '%s\n' 'export default legacyPlugin' >"$work/packed-opencode/.weave/opencode-weave.ts"
HOME="$home" PATH="$home/bin:$PATH" WEAVE_ROUTER_KEY="rk_test_key" NO_COLOR=1 \
  node "$root/bin.js" --opencode --dir "$work/packed-opencode" --quiet --base-url http://127.0.0.1:9 >/dev/null 2>&1 || true
check "the packed entrypoint removes the old OpenCode plugin" "no" \
  "$([ -e "$work/packed-opencode/.weave/opencode-weave.ts" ] && echo yes || echo no)"
check "the packed entrypoint installs OpenCode without registering a plugin" "false" \
  "$(jq -r 'has("plugin")' "$work/packed-opencode/opencode.json" 2>/dev/null || echo false)"
check "the packed entrypoint activates weave/auto" "weave/auto" \
  "$(jq -r '.model // empty' "$work/packed-opencode/opencode.json" 2>/dev/null || true)"

HOME="$home" PATH="$home/bin:$PATH" WEAVE_ROUTER_KEY="rk_test_key" NO_COLOR=1 \
  node "$root/bin.js" --claude --scope user --quiet --base-url http://127.0.0.1:9 >/dev/null 2>&1 || true
installed="$(cd "$home/.claude/commands" 2>/dev/null && ls *.md 2>/dev/null | sed 's/\.md$//' | sort | tr '\n' ' ' | sed 's/ $//')"
check "the packed entrypoint installs every Claude command" \
  "$(weave_registry_names claude | sort | tr '\n' ' ' | sed 's/ $//')" "$installed"

# Exercise the rendered project-scope commands with offline npm and router stubs.
# npm checks its cwd before adding package executables to PATH. The router stub
# records the cwd and arguments it receives after that boundary.
session_dir="$work/Claude project"
mkdir -p "$session_dir" "$work/router-bin"
git -C "$session_dir" init -q
(
  cd "$session_dir"
  HOME="$home" PATH="$home/bin:$PATH" WEAVE_ROUTER_KEY="rk_test_key" NO_COLOR=1 \
    node "$root/bin.js" --claude --scope project --quiet --base-url http://127.0.0.1:9 >/dev/null 2>&1 || true
)
cat >"$home/bin/npx" <<'NPX'
#!/usr/bin/env bash
set -eu
if [[ "$PWD" != "$HOME" || "$#" -lt 8 || "$1" != --prefix || "$2" != "$HOME" ||
  "$3" != --ignore-scripts || "$4" != --package || "$5" != @weave-os/router@latest ||
  "$6" != -y || "$7" != -- ]]; then
  printf 'unexpected npm cwd or arguments: %s | %s\n' "$PWD" "$*"
  exit 1
fi
shift 7
PATH="$ROUTER_TEST_BIN:$PATH" exec "$@"
NPX
cat >"$work/router-bin/weave-router" <<'ROUTER'
#!/usr/bin/env bash
printf '%s\n' "$PWD" "$*"
ROUTER
chmod +x "$home/bin/npx" "$work/router-bin/weave-router"
for wrapper in router-on router-off router-status models router-models; do
  case "$wrapper" in
    router-on|router-off|router-status) verb="${wrapper#router-}" ;;
    models|router-models) verb=models ;;
  esac
  command_file="$session_dir/.claude/commands/$wrapper.md"
  command="$(awk -F '`' '/`.*npx / {print $2; exit}' "$command_file")"
  if output="$(cd "$session_dir" && HOME="$home" PATH="$home/bin:$PATH" \
    ROUTER_TEST_BIN="$work/router-bin" bash -c "$command")"; then
    :
  else
    output=""
  fi
  check "the installed project /$wrapper isolates npm and preserves project scope" \
    "$(cd "$session_dir" && printf '%s\n' "$PWD" "$verb --claude --scope project")" "$output"
done

HOME="$home" PATH="$home/bin:$PATH" WEAVE_ROUTER_KEY="rk_test_key" NO_COLOR=1 \
  node "$root/bin.js" --pi --scope user --quiet --base-url http://127.0.0.1:9 >/dev/null 2>&1 || true
check "the packed entrypoint registers its own pi package" \
  "npm:@weave-os/router" \
  "$(jq -r '.packages[]? // empty' "$home/.pi/agent/settings.json" 2>/dev/null | grep -F 'npm:@weave-os/router' || true)"

# Re-install after a prior @workweave/router install must not leave both
# extensions in packages — pi would load them twice.
mkdir -p "$home/.pi/agent"
printf '%s\n' '{"defaultProvider":"weave","packages":["npm:@workweave/router","npm:@workweave/pi-router"]}' >"$home/.pi/agent/settings.json"
HOME="$home" PATH="$home/bin:$PATH" WEAVE_ROUTER_KEY="rk_test_key" NO_COLOR=1 \
  node "$root/bin.js" --pi --scope user --quiet --base-url http://127.0.0.1:9 >/dev/null 2>&1 || true
check "a weave-os re-install drops leftover workweave pi packages" \
  "npm:@weave-os/router" \
  "$(jq -r '.packages[]? // empty' "$home/.pi/agent/settings.json" 2>/dev/null | tr '\n' ' ' | sed 's/ $//')"

# The uninstall path is bundled too; a tarball that can install but not
# uninstall strands the user.
HOME="$home" PATH="$home/bin:$PATH" NO_COLOR=1 \
  node "$root/bin.js" --uninstall --claude --scope user >/dev/null 2>&1 || true
check "the packed entrypoint uninstalls what it installed" "" \
  "$(cd "$home/.claude/commands" 2>/dev/null && ls *.md 2>/dev/null | tr '\n' ' ' | sed 's/ $//')"

HOME="$home" PATH="$home/bin:$PATH" NO_COLOR=1 \
  node "$root/bin.js" --uninstall --pi --scope user >/dev/null 2>&1 || true
check "the packed entrypoint removes its pi package" "" \
  "$(jq -r '.packages[]? // empty' "$home/.pi/agent/settings.json" 2>/dev/null | grep -E 'npm:(@weave-os/router|@workweave/router)' || true)"

HOME="$home" PATH="$home/bin:$PATH" NO_COLOR=1 \
  node "$root/bin.js" --uninstall --opencode --dir "$work/packed-opencode" >/dev/null 2>&1 || true
check "the packed entrypoint leaves no OpenCode plugin directory" "no" \
  "$([ -e "$work/packed-opencode/.weave" ] && echo yes || echo no)"

# The legacy package is published from the same tarball with only its package
# name changed. Its entrypoint must identify that name and explain the
# migration while retaining the exact installer behavior.
legacy="$work/legacy"
cp -R "$root" "$legacy"
node -e '
  const fs = require("node:fs");
  const file = process.argv[1];
  const pkg = JSON.parse(fs.readFileSync(file, "utf8"));
  pkg.name = "@workweave/router";
  fs.writeFileSync(file, JSON.stringify(pkg, null, 2) + "\n");
' "$legacy/package.json"
legacy_err="$work/legacy.err"
HOME="$home" PATH="$home/bin:$PATH" WEAVE_ROUTER_KEY="rk_test_key" NO_COLOR=1 \
  node "$legacy/bin.js" --codex --scope user --quiet --base-url http://127.0.0.1:9 \
  >/dev/null 2>"$legacy_err" || true
check "the legacy entrypoint points to the renamed package" \
  "yes" "$(grep -Fq 'use @weave-os/router' "$legacy_err" && echo yes || echo no)"

printf '\n%d passed, %d failed\n' "$pass" "$fail"
[ "$fail" -eq 0 ]
