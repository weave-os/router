#!/usr/bin/env bash
# Offline tests for commit attribution choices and the bare multi-client uninstall.
set -uo pipefail
unset WEAVE_ROUTER_KEY WEAVE_USER_EMAIL

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
installer="$script_dir/../install.sh"
uninstaller="$script_dir/../uninstall.sh"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/bin" "$work/tmp"
cat >"$work/bin/curl" <<'FAKE_CURL'
#!/usr/bin/env bash
prev=""
for arg; do [ "$prev" = -w ] && printf 200; prev="$arg"; done
exit 0
FAKE_CURL
chmod +x "$work/bin/curl"

pass=0
fail=0
check() {
  local name="$1"; shift
  if "$@"; then echo "  ok   $name"; pass=$((pass + 1)); else echo "  FAIL $name"; fail=$((fail + 1)); fi
}
has() { grep -Fq -- "$2" <<<"$1"; }
lacks() { ! grep -Fq -- "$2" <<<"$1"; }
run_env() { local home="$1"; shift; mkdir -p "$home"; env HOME="$home" XDG_CACHE_HOME="$home/.cache" TMPDIR="$work/tmp" PATH="$work/bin:$PATH" NO_COLOR=1 "$@" </dev/null 2>&1; }
install() { local home="$1"; shift; run_env "$home" WEAVE_ROUTER_KEY=rk_test bash "$installer" "$@" --scope user --non-interactive --base-url http://127.0.0.1:9; }
uninstall() { local home="$1"; shift; run_env "$home" bash "$uninstaller" "$@"; }
attribution() { jq -c '.attribution // "none"' "$1/.claude/settings.json"; }
weave_attribution() { attribution "$1" | grep -q 'Co-Authored-By: Weave Router'; }
# The toggle (off/on) paths, in user scope.
toggle() { local home="$1"; shift; run_env "$home" bash "$installer" "$@" --claude --scope user --non-interactive --base-url http://127.0.0.1:9; }
# set_attribution <home> <json>: an installed (routed) settings file whose attribution the user changed.
set_attribution() { local f="$1/.claude/settings.json" merged; merged="$(jq --argjson a "$2" '.attribution = $a' "$f")"; printf '%s\n' "$merged" >"$f"; }
# The same paths in project scope: run from the repo root, which is where the
# installer looks for the git root.
project_toggle() { # project_toggle <repo> <mode>
  (cd "$1" && run_env "$2" bash "$installer" "$3" --claude --scope project --non-interactive --base-url http://127.0.0.1:9)
}

echo "commit attribution"

home="$work/attr"
out="$(install "$home" --claude)"
check "a fresh install credits Weave Router" weave_attribution "$home"
check "a fresh install says so and how to turn it off" has "$out" "re-run with --no-attribution"
out="$(install "$home" --claude --no-attribution)"
check "--no-attribution removes the credit" test "$(attribution "$home")" = '"none"'
check "--no-attribution install does not announce a credit" lacks "$out" "will credit Weave Router"
install "$home" --claude >/dev/null
check "a reinstall keeps attribution off" test "$(attribution "$home")" = '"none"'

home="$work/attr-own"
mkdir -p "$home/.claude"
printf '{"attribution":{"commit":"Co-Authored-By: Me <me@example.com>"}}\n' >"$home/.claude/settings.json"
install "$home" --claude >/dev/null
check "the user's own attribution is kept" test "$(attribution "$home")" = '{"commit":"Co-Authored-By: Me <me@example.com>"}'

home="$work/attr-pr"
mkdir -p "$home/.claude"
printf '{"env":{"ANTHROPIC_BASE_URL":"x"},"attribution":{"commit":"Co-Authored-By: Weave Router <router@weaveos.com>","pr":"made by me"}}\n' >"$home/.claude/settings.json"
install "$home" --claude --no-attribution >/dev/null
check "--no-attribution keeps a PR line the user wrote" test "$(attribution "$home")" = '{"pr":"made by me"}'

# Installs made before the weaveos.com move carry the old PR link (and, for the
# oldest, a workweave.ai commit email); the toggle and uninstall must still own them.
legacy_pr='🤖 Generated with [Weave Router](https://router.workweave.ai)'
seed_legacy() { # seed_legacy <home> <commit-email>
  mkdir -p "$1/.claude"
  jq -n --arg commit "Co-Authored-By: Weave Router <$2>" --arg pr "$legacy_pr" \
    '{env:{ANTHROPIC_BASE_URL:"x"},attribution:{commit:$commit,pr:$pr}}' >"$1/.claude/settings.json"
}

home="$work/attr-legacy-off"
seed_legacy "$home" router@weaveos.com
install "$home" --claude --no-attribution >/dev/null
check "--no-attribution removes the pre-move PR link" test "$(attribution "$home")" = '"none"'

for email in router@weaveos.com router@workweave.ai noreply@workweave.ai; do
  home="$work/attr-legacy-uninstall-$email"
  seed_legacy "$home" "$email"
  uninstall "$home" --claude >/dev/null
  check "uninstall removes a pre-move attribution ($email)" test "$(attribution "$home")" = '"none"'
done

home="$work/attr-legacy-custom-pr"
mkdir -p "$home/.claude"
jq -n --arg pr "$legacy_pr" '{env:{ANTHROPIC_BASE_URL:"x"},attribution:{commit:"Co-Authored-By: Me <me@example.com>",pr:$pr}}' >"$home/.claude/settings.json"
uninstall "$home" --claude >/dev/null
check "uninstall keeps attribution whose commit line is the user's" test "$(jq -r '.attribution.commit' "$home/.claude/settings.json")" = "Co-Authored-By: Me <me@example.com>"

echo "attribution while the router is off"

# User scope: while off, Claude Code talks to Anthropic directly, so it must
# not credit Weave Router either — and `on` puts the credit back.
home="$work/off-attr"
install "$home" --claude >/dev/null
before="$(attribution "$home")"
settings_before="$(jq -S . "$home/.claude/settings.json")"
toggle "$home" off >/dev/null
check "off keeps the rest of settings.json" test "$(jq -c '.statusLine.command // "none"' "$home/.claude/settings.json")" = "$(jq -c '.statusLine.command // "none"' <<<"$settings_before")"
check "off drops the Weave Router credit" test "$(attribution "$home")" = '"none"'
check "off really turned routing off" test "$(jq -r '.env.ANTHROPIC_BASE_URL // "direct"' "$home/.claude/settings.json")" = direct
toggle "$home" on >/dev/null
check "on restores the Weave Router credit exactly" test "$(attribution "$home")" = "$before"
check "off then on restores settings.json" test "$(jq -S . "$home/.claude/settings.json")" = "$settings_before"

# An attribution the user sets while off is theirs: on must not replace it.
home="$work/off-attr-replaced"
install "$home" --claude >/dev/null
toggle "$home" off >/dev/null
set_attribution "$home" '{"commit":"Co-Authored-By: Me <me@example.com>","pr":"made by me"}'
toggle "$home" on >/dev/null
check "on keeps an attribution the user set while off" test "$(attribution "$home")" = '{"commit":"Co-Authored-By: Me <me@example.com>","pr":"made by me"}'

# An install turned off before off parked attribution still carries the
# credit; running off again must clear it, and on must bring it back.
home="$work/off-attr-legacy"
install "$home" --claude >/dev/null
before="$(attribution "$home")"
toggle "$home" off >/dev/null
set_attribution "$home" "$before"
legacy_parked="$(jq 'del(.attribution)' "$home/.claude/.weave-parked.json")"
printf '%s\n' "$legacy_parked" >"$home/.claude/.weave-parked.json"
toggle "$home" off >/dev/null
check "off again drops the credit from an install that was already off" test "$(attribution "$home")" = '"none"'
toggle "$home" on >/dev/null
check "on then restores that credit" test "$(attribution "$home")" = "$before"

# A custom attribution is the user's, not ours: off/on must not touch it.
home="$work/off-attr-custom"
install "$home" --claude >/dev/null
set_attribution "$home" '{"commit":"Co-Authored-By: Me <me@example.com>","pr":"made by me"}'
toggle "$home" off >/dev/null
check "off keeps a custom attribution" test "$(attribution "$home")" = '{"commit":"Co-Authored-By: Me <me@example.com>","pr":"made by me"}'
toggle "$home" on >/dev/null
check "on keeps a custom attribution" test "$(attribution "$home")" = '{"commit":"Co-Authored-By: Me <me@example.com>","pr":"made by me"}'

# A partly customised attribution (ours commit line, user's PR line) is the
# user's too — the ownership rule requires both halves to be ours.
home="$work/off-attr-mixed"
install "$home" --claude >/dev/null
set_attribution "$home" '{"commit":"Co-Authored-By: Weave Router <router@weaveos.com>","pr":"made by me"}'
toggle "$home" off >/dev/null
check "off keeps a partly customised attribution" test "$(attribution "$home")" = '{"commit":"Co-Authored-By: Weave Router <router@weaveos.com>","pr":"made by me"}'

# An install that opted out of the credit stays without one.
home="$work/off-attr-none"
install "$home" --claude --no-attribution >/dev/null
toggle "$home" off >/dev/null
check "off keeps an opted-out install without a credit" test "$(attribution "$home")" = '"none"'
toggle "$home" on >/dev/null
check "on keeps an opted-out install without a credit" test "$(attribution "$home")" = '"none"'

# Project scope: the committed settings.json is never modified by off; the
# gitignored settings.local.json carries an empty override instead.
project="$work/project"
project_home="$work/project-home"
mkdir -p "$project" "$project_home"
git -C "$project" init -q
(cd "$project" && run_env "$project_home" WEAVE_ROUTER_KEY=rk_test bash "$installer" --claude --scope project --non-interactive --base-url http://127.0.0.1:9 >/dev/null 2>&1)
committed="$project/.claude/settings.json"
local_settings="$project/.claude/settings.local.json"
check "a project install credits Weave Router" test "$(jq -c '.attribution' "$committed")" = '{"commit":"Co-Authored-By: Weave Router <router@weaveos.com>","pr":"🤖 Generated with [Weave Router](https://router.weaveos.com)"}'
committed_before="$(cat "$committed")"
project_toggle "$project" "$project_home" off >/dev/null
check "off leaves the committed settings.json untouched" test "$(cat "$committed")" = "$committed_before"
check "off writes an empty attribution to settings.local.json" test "$(jq -c '.attribution' "$local_settings")" = '{"commit":"","pr":""}'
check "off records the override in the parked sidecar" test "$(jq -r '.attribution_override' "$project/.claude/.weave-parked.json")" = true
project_toggle "$project" "$project_home" on >/dev/null
check "on removes the empty override" test "$(jq -c '.attribution // "none"' "$local_settings")" = '"none"'
check "on leaves the committed settings.json untouched" test "$(cat "$committed")" = "$committed_before"

# The override is matched as JSON, so an editor reordering its keys while off
# does not strand it.
project_toggle "$project" "$project_home" off >/dev/null
reordered="$(jq '.attribution = {"pr":"","commit":""}' "$local_settings")"
printf '%s\n' "$reordered" >"$local_settings"
project_toggle "$project" "$project_home" on >/dev/null
check "on removes the override even with its keys reordered" test "$(jq -c '.attribution // "none"' "$local_settings")" = '"none"'

# Reinstalling while off turns routing back on, so the override must go too.
project_toggle "$project" "$project_home" off >/dev/null
(cd "$project" && run_env "$project_home" WEAVE_ROUTER_KEY=rk_test bash "$installer" --claude --scope project --non-interactive --base-url http://127.0.0.1:9 >/dev/null 2>&1)
check "reinstall while off removes the override" test "$(jq -c '.attribution // "none"' "$local_settings")" = '"none"'

# A blank attribution the user wrote themselves carries no marker: kept.
blank="$(jq '.attribution = {"commit":"","pr":""}' "$local_settings")"
printf '%s\n' "$blank" >"$local_settings"
project_toggle "$project" "$project_home" off >/dev/null
project_toggle "$project" "$project_home" on >/dev/null
check "on keeps a blank attribution the user wrote" test "$(jq -c '.attribution' "$local_settings")" = '{"commit":"","pr":""}'
blank="$(jq 'del(.attribution)' "$local_settings")"
printf '%s\n' "$blank" >"$local_settings"

# Uninstalling while off must not leave the credit suppressed either.
project_toggle "$project" "$project_home" off >/dev/null
(cd "$project" && run_env "$project_home" bash "$uninstaller" --claude --scope project >/dev/null 2>&1)
check "uninstall while off removes the override" test "$(jq -c '.attribution // "none"' "$local_settings" 2>/dev/null || echo '"none"')" = '"none"'

# Project scope also hides a credit it inherits from a user-scope install.
project="$work/project-inherit"
project_home="$work/project-inherit-home"
mkdir -p "$project"
git -C "$project" init -q
install "$project_home" --claude >/dev/null
(cd "$project" && run_env "$project_home" WEAVE_ROUTER_KEY=rk_test bash "$installer" --claude --scope project --no-attribution --non-interactive --base-url http://127.0.0.1:9 >/dev/null 2>&1)
local_settings="$project/.claude/settings.local.json"
project_toggle "$project" "$project_home" off >/dev/null
check "off hides a credit inherited from user scope" test "$(jq -c '.attribution' "$local_settings")" = '{"commit":"","pr":""}'
project_toggle "$project" "$project_home" on >/dev/null
check "on removes that override" test "$(jq -c '.attribution // "none"' "$local_settings")" = '"none"'

echo "bare uninstall"

home="$work/both"
mkdir -p "$home/.claude"
printf '{"hooks":{"UserPromptSubmit":[{"hooks":[{"type":"command","command":"my-own-hook.sh"},{"type":"command","command":"%s/.weave/cc-statusline.sh --prompt-hook"}]}]}}\n' "$home" >"$home/.claude/settings.json"
install "$home" --claude >/dev/null
install "$home" --claude >/dev/null
check "install registers the /router-status prompt hook once" test "$(jq '[.hooks.UserPromptSubmit[].hooks[].command | select(test("cc-statusline\\.sh\"? --prompt-hook( |$)"))] | length' "$home/.claude/settings.json")" = 1
check "install sets the /router-status prompt hook timeout to 60s" test "$(jq '[.hooks.UserPromptSubmit[].hooks[] | select(.command | test("cc-statusline\\.sh\"? --prompt-hook( |$)")) | .timeout][0]' "$home/.claude/settings.json")" = 60
check "install keeps the user's own prompt hook" test "$(jq '[.hooks.UserPromptSubmit[].hooks[].command | select(. == "my-own-hook.sh")] | length' "$home/.claude/settings.json")" = 1
check "a missing helper makes the hook a no-op" test "$(cd "$work" && sh -c "$(jq -r '.hooks.UserPromptSubmit[-1].hooks[0].command' "$home/.claude/settings.json" | sed 's#/.weave/#/.missing/#g')" </dev/null; echo $?)" = 0
install "$home" --codex >/dev/null
out="$(uninstall "$home")"
check "uninstall removes the /router-status prompt hook" test "$(jq '[.hooks.UserPromptSubmit[]?.hooks[]?.command | select(endswith("--prompt-hook"))] | length' "$home/.claude/settings.json")" = 0
check "uninstall keeps the user's own prompt hook" test "$(jq -r '.hooks.UserPromptSubmit[0].hooks[0].command' "$home/.claude/settings.json")" = my-own-hook.sh
check "bare uninstall removes Codex too" test "$(grep -c 'model_providers.weave' "$home/.codex/config.toml" 2>/dev/null || echo 0)" = 0
check "bare uninstall removes Claude Code routing" test "$(jq -r '.env.ANTHROPIC_BASE_URL // "none"' "$home/.claude/settings.json")" = none
check "bare uninstall names every client it removed" has "$out" "Removed Weave Router from: Claude Code, Codex."

home="$work/codex-only"
install "$home" --codex >/dev/null
out="$(uninstall "$home")"
check "clients without Weave Router are not reported" has "$out" "Removed Weave Router from: Codex."
check "clients without Weave Router print nothing" lacks "$out" "already uninstalled"

home="$work/off"
install "$home" --claude --no-attribution >/dev/null
run_env "$home" bash "$installer" off --claude --scope user >/dev/null
out="$(uninstall "$home")"
check "bare uninstall finds a Claude Code install that is turned off" has "$out" "Removed Weave Router from: Claude Code."

out="$(uninstall "$work/empty")"
check "nothing installed says so" has "$out" "nothing to remove"

home="$work/explicit"
install "$home" --claude >/dev/null
install "$home" --codex >/dev/null
uninstall "$home" --claude >/dev/null
check "an explicit --claude uninstall leaves Codex alone" grep -q 'model_providers.weave' "$home/.codex/config.toml"

echo "standalone --uninstall fallback"

standalone_dir="$work/standalone-install"
mkdir -p "$standalone_dir"
cp "$installer" "$standalone_dir/install.sh"
set +e
out="$(env HOME="$work/standalone-home" XDG_CACHE_HOME="$work/standalone-home/.cache" \
  WEAVE_UNINSTALL_URL= NO_COLOR=1 bash "$standalone_dir/install.sh" --uninstall </dev/null 2>&1)"
rc=$?
set -e
check "standalone --uninstall without WEAVE_UNINSTALL_URL fails closed" test "$rc" -ne 0
check "standalone --uninstall instructs npx @weave-os/router --uninstall" has "$out" "npx @weave-os/router --uninstall"

set +e
out="$(env HOME="$work/standalone-home" XDG_CACHE_HOME="$work/standalone-home/.cache" \
  WEAVE_UNINSTALL_URL= NO_COLOR=1 bash "$standalone_dir/install.sh" --uninstall --claude --scope project --dir "$work/my repo" </dev/null 2>&1)"
rc=$?
set -e
check "standalone --uninstall with flags fails closed" test "$rc" -ne 0
expected_dir="$(printf '%q' "$work/my repo")"
check "standalone --uninstall retry command preserves client, scope, and dir flags" has "$out" "npx @weave-os/router --uninstall --claude --scope project --dir $expected_dir"

bad_uninstall="$work/bad-uninstall.sh"
printf '#!/usr/bin/env bash\nif then fi (\n' >"$bad_uninstall"
set +e
out="$(env HOME="$work/standalone-home" XDG_CACHE_HOME="$work/standalone-home/.cache" \
  WEAVE_UNINSTALL_URL="file://$bad_uninstall" NO_COLOR=1 \
  bash "$standalone_dir/install.sh" --uninstall </dev/null 2>&1)"
rc=$?
set -e
check "WEAVE_UNINSTALL_URL rejects syntactically invalid bash via bash -n" test "$rc" -ne 0
check "WEAVE_UNINSTALL_URL invalid bash reports validation error" has "$out" "valid bash script"

echo
echo "$pass passed, $fail failed"
[ "$fail" -eq 0 ]
