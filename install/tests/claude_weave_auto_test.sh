#!/usr/bin/env bash
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
installer="${INSTALLER:-$script_dir/../install.sh}"
uninstaller="${UNINSTALLER:-$script_dir/../uninstall.sh}"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/bin"
printf '%s\n' '#!/usr/bin/env bash' 'exit 22' >"$work/bin/curl"
chmod +x "$work/bin/curl"

run() {
  local home="$1"
  shift
  HOME="$home" XDG_CACHE_HOME="$home/.cache" PATH="$work/bin:$PATH" ANTHROPIC_MODEL="" \
    NO_COLOR=1 WEAVE_ROUTER_KEY=rk_test WEAVE_TEST_DISPLAY_SETTINGS="${WEAVE_TEST_DISPLAY_SETTINGS:-}" \
    bash "$installer" --claude --quiet --non-interactive --base-url http://127.0.0.1:9 "$@" </dev/null >"$work/output" 2>&1
}
uninstall() {
  local home="$1"
  shift
  HOME="$home" PATH="$work/bin:$PATH" NO_COLOR=1 bash "$uninstaller" --claude "$@" </dev/null >"$work/output" 2>&1
}
picker_rows() { jq -c '[.modelPicker.options[]? | select(.model == "weave-auto[1m]")] | length' "$1"; }

fresh="$work/fresh"
mkdir -p "$fresh/.claude"
printf '%s\n' '{"modelPicker":{"options":[{"model":"my-model","label":"Mine"}]}}' >"$fresh/.claude/settings.json"
settings="$fresh/.claude/settings.json"
run "$fresh" --scope user
test "$(jq -r '.model' "$settings")" = 'weave-auto[1m]'
test "$(jq -r '.modelPicker.options[0].label' "$settings")" = "Weave Auto"
test "$(jq -r '.modelPicker.options[1].model' "$settings")" = my-model
test "$(jq -r '.env.CLAUDE_CODE_SUBAGENT_MODEL' "$settings")" = 'weave-auto[1m]'
test "$(jq -r '.env.CLAUDE_CODE_SUBAGENT_MODEL_FORCE // "unset"' "$settings")" = unset
jq -r '.env.ANTHROPIC_CUSTOM_HEADERS' "$settings" | grep -qx 'X-Weave-Model-Passthrough: 1'
run "$fresh" --scope user
test "$(picker_rows "$settings")" = 1

# Off removes the picker row and default so Claude Code never sends weave-auto to Anthropic.
run "$fresh" off --scope user
test "$(jq -r '.model // "unset"' "$settings")" = unset
test "$(jq -r '.env.CLAUDE_CODE_SUBAGENT_MODEL // "unset"' "$settings")" = unset
test "$(picker_rows "$settings")" = 0
run "$fresh" on --scope user
test "$(jq -r '.model' "$settings")" = 'weave-auto[1m]'
test "$(jq -r '.env.CLAUDE_CODE_SUBAGENT_MODEL' "$settings")" = 'weave-auto[1m]'
test "$(jq -r '.env.CLAUDE_CODE_SUBAGENT_MODEL_FORCE // "unset"' "$settings")" = unset
test "$(picker_rows "$settings")" = 1

uninstall "$fresh" --scope user
test "$(jq -r '.model // "unset"' "$settings")" = unset
test "$(jq -c '.modelPicker' "$settings")" = '{"options":[{"model":"my-model","label":"Mine"}]}'

# A plain weave-auto (picked before the 1M default) moves to the [1m] row.
legacy="$work/legacy"
mkdir -p "$legacy/.claude"
printf '%s\n' '{"model":"weave-auto","modelPicker":{"options":[{"model":"weave-auto"}]},"env":{"ANTHROPIC_CUSTOM_HEADERS":"X-Weave-Model-Passthrough: 1"}}' >"$legacy/.claude/settings.json"
run "$legacy" --scope user
test "$(jq -r '.model' "$legacy/.claude/settings.json")" = 'weave-auto[1m]'
test "$(jq -c '[.modelPicker.options[].model]' "$legacy/.claude/settings.json")" = '["weave-auto[1m]"]'

# A model saved before passthrough was always routed, so the first passthrough
# install moves it to Weave Auto. After that a model the user picks stays.
chosen="$work/chosen"
mkdir -p "$chosen/.claude"
printf '%s\n' '{"model":"opus","env":{"ANTHROPIC_MODEL":"opus"}}' >"$chosen/.claude/settings.json"
run "$chosen" --scope user
test "$(jq -r '.model' "$chosen/.claude/settings.json")" = 'weave-auto[1m]'
test "$(jq -r '.env.ANTHROPIC_MODEL // "unset"' "$chosen/.claude/settings.json")" = unset
test "$(picker_rows "$chosen/.claude/settings.json")" = 1
jq '.model = "opus"' "$chosen/.claude/settings.json" >"$work/picked" && mv "$work/picked" "$chosen/.claude/settings.json"
run "$chosen" --scope user
test "$(jq -r '.model' "$chosen/.claude/settings.json")" = opus
test "$(picker_rows "$chosen/.claude/settings.json")" = 1
run "$chosen" off --scope user
run "$chosen" on --scope user
test "$(jq -r '.model' "$chosen/.claude/settings.json")" = opus

# A source the install can't edit can still pick a model ahead of Weave Auto,
# so the install names each one; a clean setup gets no warning.
shadowed="$work/shadowed"
shadowed_repo="$work/shadowed-repo"
mkdir -p "$shadowed/.claude" "$shadowed_repo/.claude"
git -C "$shadowed_repo" init -q
(cd "$work" && run "$shadowed" --scope user)
if grep -qF "won't start on Weave Auto" "$work/output"; then exit 1; fi
rm -rf "$shadowed/.claude" && mkdir -p "$shadowed/.claude"
printf '%s\n' 'export ANTHROPIC_MODEL=opus' >"$shadowed/.zshrc"
printf '%s\n' '{"model":"opus"}' >"$shadowed_repo/.claude/settings.local.json"
(cd "$shadowed_repo" && run "$shadowed" --scope user)
test "$(jq -r '.model' "$shadowed/.claude/settings.json")" = 'weave-auto[1m]'
grep -qF "won't start on Weave Auto" "$work/output"
grep -qF "ANTHROPIC_MODEL exported in $shadowed/.zshrc" "$work/output"
grep -qF "model opus in $shadowed_repo/.claude/settings.local.json" "$work/output"

# Only settings that actually win are named: an unexported assignment, a
# Weave Auto env, or a project pin under a Weave Auto local pick stay quiet.
rm -rf "$shadowed/.claude" && mkdir -p "$shadowed/.claude"
printf '%s\n' 'ANTHROPIC_MODEL=opus' >"$shadowed/.zshrc"
printf '%s\n' '{"model":"opus","env":{"ANTHROPIC_MODEL":"weave-auto[1m]"}}' >"$shadowed_repo/.claude/settings.json"
printf '%s\n' '{"model":"weave-auto[1m]"}' >"$shadowed_repo/.claude/settings.local.json"
(cd "$shadowed_repo" && run "$shadowed" --scope user)
if grep -qF "won't start on Weave Auto" "$work/output"; then exit 1; fi

# Shared settings can't smuggle terminal escapes into the warning.
rm -rf "$shadowed/.claude" && mkdir -p "$shadowed/.claude"
rm -f "$shadowed_repo/.claude/settings.json"
printf '{"model":"opus\\u001b[2Jx"}\n' >"$shadowed_repo/.claude/settings.local.json"
(cd "$shadowed_repo" && run "$shadowed" --scope user)
grep -qF "model opus[2Jx in $shadowed_repo/.claude/settings.local.json" "$work/output"
if grep -q $'\x1b' "$work/output"; then exit 1; fi
rm -rf "$shadowed/.claude" && mkdir -p "$shadowed/.claude"
printf '{"model":"opus\\nfake step"}\n' >"$shadowed_repo/.claude/settings.local.json"
(cd "$shadowed_repo" && run "$shadowed" --scope user)
grep -qF "model opusfake step in $shadowed_repo/.claude/settings.local.json" "$work/output"

# A Weave Auto ANTHROPIC_MODEL anywhere outranks every model pin.
rm -rf "$shadowed/.claude" && mkdir -p "$shadowed/.claude"
printf '%s\n' 'export ANTHROPIC_MODEL="weave-auto[1m]"' >"$shadowed/.zshrc"
printf '%s\n' '{"env":{"ANTHROPIC_MODEL":"weave-auto"}}' >"$shadowed_repo/.claude/settings.json"
printf '%s\n' '{"model":"opus"}' >"$shadowed_repo/.claude/settings.local.json"
(cd "$shadowed_repo" && run "$shadowed" --scope user)
if grep -qF "won't start on Weave Auto" "$work/output"; then exit 1; fi
rm -f "$shadowed_repo/.claude/settings.json"
# A startup file may belong to another shell, so its Weave Auto export doesn't hide a pin.
rm -rf "$shadowed/.claude" && mkdir -p "$shadowed/.claude"
(cd "$shadowed_repo" && run "$shadowed" --scope user)
grep -qF "model opus in $shadowed_repo/.claude/settings.local.json" "$work/output"

# Project scope keeps the default and the passthrough header out of committed settings.
project_home="$work/project-home"
project="$work/project"
mkdir -p "$project_home" "$project"
git -C "$project" init -q
(cd "$project" && run "$project_home" --scope project)
test "$(jq -r '.model // "unset"' "$project/.claude/settings.json")" = unset
test "$(jq -r '.env.CLAUDE_CODE_SUBAGENT_MODEL // "unset"' "$project/.claude/settings.json")" = unset
test "$(jq -r '.env.CLAUDE_CODE_SUBAGENT_MODEL_FORCE // "unset"' "$project/.claude/settings.json")" = unset
test "$(jq -r '.model' "$project/.claude/settings.local.json")" = 'weave-auto[1m]'
test "$(jq -r '.env.CLAUDE_CODE_SUBAGENT_MODEL' "$project/.claude/settings.local.json")" = 'weave-auto[1m]'
test "$(jq -r '.env.CLAUDE_CODE_SUBAGENT_MODEL_FORCE // "unset"' "$project/.claude/settings.local.json")" = unset
test "$(picker_rows "$project/.claude/settings.local.json")" = 1
(cd "$project" && run "$project_home" off --scope project)
test "$(jq -r '.model // "unset"' "$project/.claude/settings.local.json")" = unset
test "$(jq -r '.env.CLAUDE_CODE_SUBAGENT_MODEL // "unset"' "$project/.claude/settings.local.json")" = unset
(cd "$project" && run "$project_home" on --scope project)
test "$(jq -r '.model' "$project/.claude/settings.local.json")" = 'weave-auto[1m]'
test "$(jq -r '.env.CLAUDE_CODE_SUBAGENT_MODEL' "$project/.claude/settings.local.json")" = 'weave-auto[1m]'
test "$(jq -r '.env.CLAUDE_CODE_SUBAGENT_MODEL_FORCE // "unset"' "$project/.claude/settings.local.json")" = unset
(cd "$project" && uninstall "$project_home" --scope project)
test "$(jq -r '.model // "unset"' "$project/.claude/settings.local.json")" = unset

# A user-configured CLAUDE_CODE_SUBAGENT_MODEL survives install, off, and on.
custom_subagent="$work/custom-subagent"
mkdir -p "$custom_subagent/.claude"
printf '%s\n' '{"env":{"CLAUDE_CODE_SUBAGENT_MODEL":"claude-sonnet-4-6"}}' >"$custom_subagent/.claude/settings.json"
run "$custom_subagent" --scope user
test "$(jq -r '.env.CLAUDE_CODE_SUBAGENT_MODEL' "$custom_subagent/.claude/settings.json")" = claude-sonnet-4-6
test "$(jq -r '.env.CLAUDE_CODE_SUBAGENT_MODEL_FORCE // "unset"' "$custom_subagent/.claude/settings.json")" = unset
run "$custom_subagent" off --scope user
test "$(jq -r '.env.CLAUDE_CODE_SUBAGENT_MODEL' "$custom_subagent/.claude/settings.json")" = claude-sonnet-4-6
run "$custom_subagent" on --scope user
test "$(jq -r '.env.CLAUDE_CODE_SUBAGENT_MODEL' "$custom_subagent/.claude/settings.json")" = claude-sonnet-4-6

custom_subagent_proj="$work/custom-subagent-project"
mkdir -p "$custom_subagent_proj/.claude"
git -C "$custom_subagent_proj" init -q
printf '%s\n' '{"env":{"CLAUDE_CODE_SUBAGENT_MODEL":"claude-sonnet-4-6"}}' >"$custom_subagent_proj/.claude/settings.local.json"
(cd "$custom_subagent_proj" && run "$custom_subagent" --scope project)
test "$(jq -r '.env.CLAUDE_CODE_SUBAGENT_MODEL' "$custom_subagent_proj/.claude/settings.local.json")" = claude-sonnet-4-6
test "$(jq -r '.env.CLAUDE_CODE_SUBAGENT_MODEL_FORCE // "unset"' "$custom_subagent_proj/.claude/settings.local.json")" = unset
(cd "$custom_subagent_proj" && run "$custom_subagent" off --scope project)
test "$(jq -r '.env.CLAUDE_CODE_SUBAGENT_MODEL' "$custom_subagent_proj/.claude/settings.local.json")" = claude-sonnet-4-6
(cd "$custom_subagent_proj" && run "$custom_subagent" on --scope project)
test "$(jq -r '.env.CLAUDE_CODE_SUBAGENT_MODEL' "$custom_subagent_proj/.claude/settings.local.json")" = claude-sonnet-4-6

# Project off must not expose a user-scope Weave Auto default to Anthropic.
user_and_project_home="$work/user-and-project-home"
user_and_project="$work/user-and-project"
mkdir -p "$user_and_project_home" "$user_and_project"
git -C "$user_and_project" init -q
run "$user_and_project_home" --scope user
(cd "$user_and_project" && run "$user_and_project_home" --scope project)
(cd "$user_and_project" && run "$user_and_project_home" off --scope project)
test "$(jq -r '.model' "$user_and_project/.claude/settings.local.json")" = opus
(cd "$user_and_project" && run "$user_and_project_home" on --scope project)
test "$(jq -r '.model' "$user_and_project/.claude/settings.local.json")" = 'weave-auto[1m]'
test "$(picker_rows "$project/.claude/settings.local.json")" = 0

# A blind experiment subject installs without the Weave Auto row or pick; the
# statusline restores both from the marker once the experiment ends.
cat >"$work/bin/curl" <<'SHIM'
#!/usr/bin/env bash
out="" url=""
while [ $# -gt 0 ]; do
  case "$1" in
    -o) out="$2"; shift ;;
    -w|-X|-H|--header|--max-time|--data-binary|-K) shift ;;
    -*) ;;
    *) url="$1" ;;
  esac
  shift
done
case "$url" in
  */v1/display-settings) [ -n "${WEAVE_TEST_DISPLAY_SETTINGS:-}" ] || exit 22 ;;
  *) exit 22 ;;
esac
if [ -n "$out" ]; then
  printf '%s' "$WEAVE_TEST_DISPLAY_SETTINGS" >"$out"
  printf '200'
else
  printf '%s' "$WEAVE_TEST_DISPLAY_SETTINGS"
fi
SHIM
chmod +x "$work/bin/curl"
subject="$work/subject"
mkdir -p "$subject/.claude"
printf '%s\n' '{"modelPicker":{"options":[{"model":"my-model","label":"Mine"}]}}' >"$subject/.claude/settings.json"
WEAVE_TEST_DISPLAY_SETTINGS='{"hide_weave_auto": true}' run "$subject" --scope user
test "$(jq -r '.model // "unset"' "$subject/.claude/settings.json")" = unset
test "$(jq -c '[.modelPicker.options[].model]' "$subject/.claude/settings.json")" = '["my-model"]'
test "$(jq -r '.model' "$subject/.claude/.weave-auto-hidden-settings.json")" = 'weave-auto[1m]'
test "$(jq -r '.option.label' "$subject/.claude/.weave-auto-hidden-settings.json")" = "Weave Auto"
WEAVE_TEST_DISPLAY_SETTINGS='{"hide_weave_auto": false}' run "$subject" --scope user
test "$(picker_rows "$subject/.claude/settings.json")" = 1

echo "Claude Weave Auto installer regression tests passed"
