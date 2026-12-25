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

# Only what the installer writes is Weave evidence. Claude Code pointed at the
# user's own gateway must come through a bare uninstall byte for byte, auth
# token included, even when that token happens to start with rk_ or another
# setting mentions Weave Router.
foreign_gateway() {
  local token="$1" extra="$2"
  printf '{"env":{"ANTHROPIC_BASE_URL":"https://llm-gateway.example.com","ANTHROPIC_AUTH_TOKEN":"%s","ANTHROPIC_CUSTOM_HEADERS":"X-Team: infra","ENABLE_TOOL_SEARCH":"false"}%s}\n' "$token" "$extra"
}
for fixture in plain rk-token; do
  home="$work/foreign-gateway-$fixture"
  mkdir -p "$home/.claude"
  case "$fixture" in
    plain)    foreign_gateway gateway-token "" ;;
    rk-token) foreign_gateway rk_live_gateway ',"companyAnnouncements":["Weave Router is not used here"]' ;;
  esac >"$home/.claude/settings.json"
  cp "$home/.claude/settings.json" "$work/foreign-gateway-$fixture.json"
  install "$home" --codex >/dev/null
  out="$(uninstall "$home")"
  check "bare uninstall leaves a Claude Code gateway it never configured ($fixture)" cmp -s "$home/.claude/settings.json" "$work/foreign-gateway-$fixture.json"
  check "bare uninstall does not report a foreign Claude Code gateway ($fixture)" has "$out" "Removed Weave Router from: Codex."
done

# A project's own .claude/cc-statusline.sh, without the installer's marker, is
# not Weave evidence either.
home="$work/foreign-gateway-statusline"
project="$work/foreign-gateway-statusline-repo"
mkdir -p "$project/.claude"
git -C "$project" init -q
# The project's statusline command is literal JSON text, not a shell expansion.
# shellcheck disable=SC2016
foreign_gateway gateway-token ',"statusLine":{"type":"command","command":"${CLAUDE_PROJECT_DIR}/.claude/cc-statusline.sh"}' >"$project/.claude/settings.json"
printf '%s\n' '#!/bin/sh' 'echo mine' >"$project/.claude/cc-statusline.sh"
cp "$project/.claude/settings.json" "$work/foreign-gateway-statusline.json"
out="$(cd "$project" && run_env "$home" bash "$uninstaller" --scope project)"
check "bare uninstall leaves a project gateway with its own cc-statusline.sh" cmp -s "$project/.claude/settings.json" "$work/foreign-gateway-statusline.json"
check "bare uninstall keeps the project's own cc-statusline.sh" test -f "$project/.claude/cc-statusline.sh"
check "bare uninstall finds nothing in that project" has "$out" "nothing to remove"

# Without attribution or our statusline, the router key still marks the install:
# in settings.json at user scope, and only in settings.local.json at project scope.
home="$work/key-only"
mkdir -p "$home/.claude"
printf '%s\n' '{"statusLine":{"type":"command","command":"my-status.sh"}}' >"$home/.claude/settings.json"
install "$home" --claude --no-attribution >/dev/null
out="$(uninstall "$home")"
check "bare uninstall finds a user install by its router key" has "$out" "Removed Weave Router from: Claude Code."
check "bare uninstall removes that install's routing" test "$(jq -r '.env.ANTHROPIC_BASE_URL // "none"' "$home/.claude/settings.json")" = none

home="$work/project-key-only"
project="$work/project-key-only-repo"
mkdir -p "$project/.claude"
git -C "$project" init -q
printf '%s\n' '{"statusLine":{"type":"command","command":"my-status.sh"}}' >"$project/.claude/settings.json"
(cd "$project" && run_env "$home" WEAVE_ROUTER_KEY=rk_test bash "$installer" --claude --no-attribution --scope project --non-interactive --base-url http://127.0.0.1:9 >/dev/null)
out="$(cd "$project" && run_env "$home" bash "$uninstaller" --scope project)"
check "bare uninstall finds a project install keyed only in settings.local.json" has "$out" "Removed Weave Router from: Claude Code."
check "bare uninstall removes the project's committed routing" test "$(jq -r '.env.ANTHROPIC_BASE_URL // "none"' "$project/.claude/settings.json")" = none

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
