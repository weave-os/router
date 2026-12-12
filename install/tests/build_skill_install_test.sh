#!/usr/bin/env bash
#
# Offline regression tests for the managed build skill: Claude Code and Codex
# installs copy the tree, refresh managed copies, preserve user-owned files,
# and uninstall removes only what the installer recorded.

set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
installer="${INSTALLER:-$script_dir/../install.sh}"
uninstaller="${UNINSTALLER:-$(dirname "$installer")/uninstall.sh}"
[ -f "$installer" ] || { echo "cannot find installer at $installer" >&2; exit 1; }

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
fake_bin="$work/bin"
mkdir -p "$fake_bin"
printf '%s\n' '#!/usr/bin/env bash' 'exit 22' >"$fake_bin/curl"
chmod +x "$fake_bin/curl"

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

run() {
  local home="$1"
  shift
  HOME="$home" PATH="$fake_bin:$PATH" WEAVE_ROUTER_KEY="rk_test_key" NO_COLOR=1 \
    bash "$@" </dev/null >"$work/out.log" 2>&1 || { cat "$work/out.log" >&2; fail "command failed: $*"; }
}

managed="<!-- weave-router managed build skill -->"

# Claude Code: skill tree plus agent definitions.
home="$work/claude"
mkdir -p "$home"
run "$home" "$installer" --claude --scope user --quiet --non-interactive --base-url http://127.0.0.1:9
skill="$home/.claude/skills/build"
grep -Fq "$managed" "$skill/SKILL.md" || fail "Claude build skill not installed"
for rel in references/worker-contracts.md references/client-controls.md references/pr-loop.md; do
  [ -f "$skill/$rel" ] || fail "Claude build skill missing $rel"
done
[ -x "$skill/scripts/pin-coordinator.sh" ] || fail "pin-coordinator.sh is not executable"
[ ! -e "$skill/agents" ] || fail "agent definitions leaked into the skill tree"
for agent in build-researcher build-implementer build-verifier build-reviewer; do
  grep -Fq "<!-- weave-router managed agent: $agent -->" "$home/.claude/agents/$agent.md" \
    || fail "Claude agent $agent not installed"
  ! grep -q '^model:' "$home/.claude/agents/$agent.md" || fail "agent $agent pins a model instead of routing"
done
[ "$(bash "$skill/scripts/pin-coordinator.sh")" = " /force-parent claude-opus-5-5" ] \
  || fail "coordinator pin does not default to claude-opus-5-5"

# A reinstall refreshes managed files, drops stale ones, and keeps user files.
printf 'stale\n' >"$skill/references/stale.md"
printf 'references/stale.md\n' >>"$skill/.weave-router-files"
printf 'mine\n' >"$skill/notes.md"
printf 'edited\n' >>"$skill/SKILL.md"
printf 'user agent\n' >"$home/.claude/agents/my-agent.md"
run "$home" "$installer" --claude --scope user --quiet --non-interactive --base-url http://127.0.0.1:9
[ ! -e "$skill/references/stale.md" ] || fail "reinstall kept a stale managed file"
! grep -Fxq edited "$skill/SKILL.md" || fail "reinstall did not refresh SKILL.md"
[ -f "$skill/notes.md" ] || fail "reinstall removed a user file inside the skill"

# Manifest entries behind a symlinked directory, and a symlinked manifest, never
# reach outside the skill.
outside="$work/outside"
mkdir -p "$outside"
printf 'keep\n' >"$outside/victim.md"
mv "$skill/references" "$work/references.real"
ln -s "$outside" "$skill/references"
printf 'references/victim.md\nreferences/deep/victim.md\n' >>"$skill/.weave-router-files"
mkdir -p "$outside/deep"
printf 'keep\n' >"$outside/deep/victim.md"
run "$home" "$installer" --claude --scope user --quiet --non-interactive --base-url http://127.0.0.1:9
[ -f "$outside/victim.md" ] || fail "reinstall deleted a file through a symlinked directory"
[ -f "$outside/deep/victim.md" ] || fail "reinstall deleted a nested file through a symlinked directory"
rm "$skill/references"
mv "$work/references.real" "$skill/references"
rm "$skill/.weave-router-files"
ln -s "$outside/manifest" "$skill/.weave-router-files"
run "$home" "$installer" --claude --scope user --quiet --non-interactive --base-url http://127.0.0.1:9
[ ! -e "$outside/manifest" ] || fail "reinstall wrote the manifest through a symlink"
[ ! -L "$skill/.weave-router-files" ] || fail "reinstall kept a symlinked manifest"

run "$home" "$uninstaller" --claude --scope user
[ ! -e "$skill/SKILL.md" ] || fail "uninstall left the managed SKILL.md"
[ -f "$skill/notes.md" ] || fail "uninstall removed a user file inside the skill"
for agent in build-researcher build-implementer build-verifier build-reviewer; do
  [ ! -e "$home/.claude/agents/$agent.md" ] || fail "uninstall left agent $agent"
done
[ -f "$home/.claude/agents/my-agent.md" ] || fail "uninstall removed a user agent"

# A user-owned build skill is never overwritten, and its agents stay unmanaged.
home="$work/claude-user-skill"
mkdir -p "$home/.claude/skills/build"
printf 'my build skill\n' >"$home/.claude/skills/build/SKILL.md"
run "$home" "$installer" --claude --scope user --quiet --non-interactive --base-url http://127.0.0.1:9
[ "$(cat "$home/.claude/skills/build/SKILL.md")" = "my build skill" ] || fail "installer overwrote a user build skill"
[ ! -e "$home/.claude/agents/build-researcher.md" ] || fail "installer added agents beside a user build skill"
run "$home" "$uninstaller" --claude --scope user
[ "$(cat "$home/.claude/skills/build/SKILL.md")" = "my build skill" ] || fail "uninstall removed a user build skill"

# A user-owned agent with a build-* name is never overwritten or removed.
home="$work/claude-user-agent"
mkdir -p "$home/.claude/agents"
printf 'my reviewer\n' >"$home/.claude/agents/build-reviewer.md"
run "$home" "$installer" --claude --scope user --quiet --non-interactive --base-url http://127.0.0.1:9
[ "$(cat "$home/.claude/agents/build-reviewer.md")" = "my reviewer" ] || fail "installer overwrote a user agent"
[ -f "$home/.claude/agents/build-researcher.md" ] || fail "installer skipped unrelated managed agents"
run "$home" "$uninstaller" --claude --scope user
[ "$(cat "$home/.claude/agents/build-reviewer.md")" = "my reviewer" ] || fail "uninstall removed a user agent"
[ ! -e "$home/.claude/agents/build-researcher.md" ] || fail "uninstall left a managed agent"

# Project scope: a repo that ships .claude/skills (or .claude/agents) as a
# symlink skips the optional build skill instead of aborting, so the gitignore
# update and verification still run. Nothing is written through the link.
home="$work/claude-project-symlink"
project="$work/project-symlink"
mkdir -p "$home" "$project/.agents/skills"
git -C "$project" init -q
mkdir -p "$project/.claude"
ln -s ../.agents/skills "$project/.claude/skills"
(cd "$project" && run "$home" "$installer" --claude --scope project --quiet --non-interactive --base-url http://127.0.0.1:9)
[ -z "$(ls -A "$project/.agents/skills")" ] || fail "project install wrote through a symlinked skills dir"
grep -Fq "$project/.claude/skills is a symlink" "$work/out.log" || fail "project install did not warn about the symlinked skills dir"
grep -Fxq ".claude/settings.local.json" "$project/.gitignore" || fail "project install skipped the .gitignore update"
[ -f "$project/.claude/settings.json" ] || fail "project install did not write settings.json"

rm "$project/.claude/skills" "$project/.gitignore"
mkdir -p "$project/.agents/agents"
ln -s ../.agents/agents "$project/.claude/agents"
(cd "$project" && run "$home" "$installer" --claude --scope project --quiet --non-interactive --base-url http://127.0.0.1:9)
grep -Fq "$managed" "$project/.claude/skills/build/SKILL.md" || fail "project build skill not installed beside symlinked agents"
[ -z "$(ls -A "$project/.agents/agents")" ] || fail "project install wrote through a symlinked agents dir"
grep -Fq "$project/.claude/agents is a symlink" "$work/out.log" || fail "project install did not warn about the symlinked agents dir"
grep -Fxq ".claude/settings.local.json" "$project/.gitignore" || fail "project install skipped the .gitignore update"

# A symlinked directory INSIDE the skill tree is never written through, and the
# skill still installs around it. Nothing is written through the link, and
# mkdir -p cannot create the rest of the path out here.
outside="$work/skill-outside"
mkdir -p "$outside"
rm -rf "$project/.claude/skills/build/references"
ln -s "$outside" "$project/.claude/skills/build/references"
(cd "$project" && run "$home" "$installer" --claude --scope project --quiet --non-interactive --base-url http://127.0.0.1:9)
[ -z "$(ls -A "$outside")" ] || fail "install wrote through a symlinked directory inside the skill"
grep -Fq "behind a symlink" "$work/out.log" || fail "install did not warn about a symlinked directory inside the skill"
grep -Fq "$managed" "$project/.claude/skills/build/SKILL.md" || fail "install aborted instead of skipping a symlinked skill dir"
rm "$project/.claude/skills/build/references"

# A symlink below a REAL intermediate directory is never written through either.
# The shipped tree has no source entry nested that deep, so this uses a copy of
# the installer carrying one: references/managed/deep/entry.md, with the link at
# references/managed. The direct parent (references/managed/deep) is real, which
# is all a dirname-only check looks at, so it would cp through the link; only
# the per-component walk refuses.
deep_installer="$work/install-deep"
cp -R "$script_dir/.." "$deep_installer"
mkdir -p "$deep_installer/skills/build/references/managed/deep"
printf 'managed\n' >"$deep_installer/skills/build/references/managed/deep/entry.md"
outside="$work/skill-outside-deep"
mkdir -p "$outside"
rm -rf "$project/.claude/skills/build/references"
mkdir -p "$project/.claude/skills/build/references"
ln -s "$outside" "$project/.claude/skills/build/references/managed"
(cd "$project" && run "$home" "$deep_installer/install.sh" --claude --scope project --quiet --non-interactive --base-url http://127.0.0.1:9)
[ -z "$(ls -A "$outside")" ] || fail "install wrote through a symlink below a real directory"
grep -Fq "behind a symlink" "$work/out.log" || fail "install did not warn about a symlink below a real directory"
[ -f "$project/.claude/skills/build/references/pr-loop.md" ] || fail "install skipped a real directory beside a nested symlink"
grep -Fq "$managed" "$project/.claude/skills/build/SKILL.md" || fail "install did not complete around a nested symlink"
rm -rf "$project/.claude/skills/build/references" "$deep_installer"

# Codex: skill tree only; Codex subagents are spawned inline.
home="$work/codex"
mkdir -p "$home"
run "$home" "$installer" --codex --scope user --quiet --base-url http://127.0.0.1:9
skill="$home/.codex/skills/build"
grep -Fq "$managed" "$skill/SKILL.md" || fail "Codex build skill not installed"
[ -x "$skill/scripts/pin-coordinator.sh" ] || fail "Codex pin-coordinator.sh is not executable"
[ ! -e "$skill/agents" ] || fail "agent definitions leaked into the Codex skill"
run "$home" "$uninstaller" --codex --scope user
[ ! -e "$skill" ] || fail "Codex uninstall left the build skill"

# Uninstall never follows a symlinked directory or manifest out of the skill.
home="$work/codex-symlink"
mkdir -p "$home"
run "$home" "$installer" --codex --scope user --quiet --non-interactive --base-url http://127.0.0.1:9
skill="$home/.codex/skills/build"
outside="$work/outside-uninstall"
mkdir -p "$outside/deep"
printf 'keep\n' >"$outside/victim.md"
printf 'keep\n' >"$outside/deep/victim.md"
rm -rf "$skill/references"
ln -s "$outside" "$skill/references"
printf 'references/victim.md\nreferences/deep/victim.md\n' >>"$skill/.weave-router-files"
run "$home" "$uninstaller" --codex --scope user
[ -f "$outside/victim.md" ] || fail "uninstall deleted a file through a symlinked directory"
[ -f "$outside/deep/victim.md" ] || fail "uninstall deleted a nested file through a symlinked directory"

echo "Build skill installer tests passed"
