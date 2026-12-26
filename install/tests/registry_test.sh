#!/usr/bin/env bash
#
# Registry consistency + cross-client installer coverage.
#
# The registry in install/directives.tsv is the single declaration of which
# router directive each client gets. These tests assert that every client's
# real install output matches it, so adding a directive to one client without
# the others fails here rather than silently shipping.

# Every `ls` here lists installer-created names in a temp dir this test just
# built, so find(1) buys nothing (SC2012/SC2035). Registry rows are read
# positionally with `read -r`, so unread fields still have to consume their
# columns (SC2034). File-scoped: a directive only applies file-wide when it
# precedes the first command.
# shellcheck disable=SC2012,SC2034,SC2035
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
install_dir="$script_dir/.."
installer="${INSTALLER:-$install_dir/install.sh}"
uninstaller="${UNINSTALLER:-$install_dir/uninstall.sh}"
registry="$install_dir/directives.tsv"
# shellcheck disable=SC1091
. "$install_dir/registry.sh"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
fake_bin="$work/bin"
mkdir -p "$fake_bin"
printf '%s\n' '#!/usr/bin/env bash' 'exit 22' >"$fake_bin/curl"
chmod +x "$fake_bin/curl"
# shellcheck disable=SC2016 # Preserve the stub's literal $1 for its execution.
printf '%s\n' '#!/usr/bin/env bash' 'if [ "${1:-}" = "--version" ]; then echo "2.0.18"; fi' >"$fake_bin/opencode"
chmod +x "$fake_bin/opencode"
test_path="$fake_bin:$PATH"

pass=0
fail=0
ok()   { printf '  ok   %s\n' "$1"; pass=$((pass + 1)); }
no()   { printf '  FAIL %s\n         expected: %s\n         actual:   %s\n' "$1" "$2" "$3"; fail=$((fail + 1)); }
check() { # check <name> <expected> <actual>
  if [ "$2" = "$3" ]; then ok "$1"; else no "$1" "$2" "$3"; fi
}

printf 'registry\n'

# ---------- registry shape ----------

bad_rows=""
while IFS='|' read -r canonical aliases capability claude codex opencode pi cursor adapter; do
  [ -n "$canonical" ] || continue
  case "$capability" in
    prompt|local-toggle) ;;
    *) bad_rows="$bad_rows $canonical:capability=$capability" ;;
  esac
  for value in "$claude" "$codex" "$opencode" "$pi"; do
    case "$value" in yes|no) ;; *) bad_rows="$bad_rows $canonical:client=$value" ;; esac
  done
  # Cursor has no installer-owned command surface; the registry must say so
  # rather than implying this installer can write Cursor's settings.
  [ "$cursor" = manual ] || bad_rows="$bad_rows $canonical:cursor=$cursor"
done < <(weave_registry_rows)
check "every row declares a known capability and client support" "" "$bad_rows"

# Names repeated across clients are the same directive installed for each of
# them (Codex ships most of Claude Code's set as skills). Pinning the exact
# overlap catches a genuine collision — two *different* directives claiming one
# filename — which would otherwise hide in this list.
dupes="$(weave_registry_names claude; weave_registry_names codex; weave_registry_names opencode)"
dupes="$(printf '%s\n' "$dupes" | sort | uniq -d | tr '\n' ' ' | sed 's/ $//')"
check "names shared across clients are the expected shared directives" \
  "fm force-model force-parent list-models rf router-feedback router-help router-off router-on router-session router-status ufm unforce-model weave-subagents" "$dupes"

check "an alias resolves to its canonical directive" "force-model" "$(weave_registry_canonical_for fm)"
check "a canonical name resolves to itself" "router-feedback" "$(weave_registry_canonical_for router-feedback)"

# Pi implements /fm and /ufm in its extension rather than through installed
# files. Its registered names must still match the shared registry.
pi_registered="$(grep -hoE '"(fm|force-model|force-parent|ufm|unforce-model)"' \
  "$install_dir/pi-router/src/force-model.ts" \
  | tr -d '"' | sort -u | tr '\n' ' ' | sed 's/ $//')"
check "the pi extension registers exactly the registry's pi names" \
  "$(weave_registry_names pi | sort -u | tr '\n' ' ' | sed 's/ $//')" "$pi_registered"

# Every prompt directive Codex supports needs a native skill asset, and no
# skill may ship without a registry entry.
missing=""
while IFS= read -r name; do
  [ -f "$install_dir/codex-skills/$name/SKILL.md" ] || missing="$missing $name"
done < <(weave_registry_skill_names codex)
check "every Codex prompt directive has a skill asset" "" "$missing"

orphans=""
for dir in "$install_dir"/codex-skills/*/; do
  name="$(basename "$dir")"
  weave_registry_canonical_for "$name" >/dev/null || orphans="$orphans $name"
done
check "no Codex skill ships without a registry entry" "" "$orphans"

# Every command wrapper must parse as front matter + body, and every generated
# shell asset must be syntactically valid.
bad_md=""
for f in "$install_dir"/commands/*.md; do
  [ "$(head -n 1 "$f")" = "---" ] || bad_md="$bad_md $(basename "$f")"
done
check "every command wrapper opens with YAML front matter" "" "$bad_md"

bad_sh=""
for f in "$install_dir"/registry.sh "$install_dir"/install.sh "$install_dir"/uninstall.sh "$install_dir"/cc-statusline.sh; do
  bash -n "$f" 2>/dev/null || bad_sh="$bad_sh $(basename "$f")"
done
check "every shell asset parses" "" "$bad_sh"

# install.sh is served standalone (WorkWeave serves it for `curl | sh`), so it
# embeds the registry data and helpers rather than sourcing them. Embedded and
# canonical copies must stay byte-identical, or a directive added to the
# registry would never reach the standalone installer.
embedded_data="$(awk '/^WEAVE_REGISTRY_DATA=\$\(cat <<.WEAVE_REGISTRY_EOF.$/{f=1;next} /^WEAVE_REGISTRY_EOF$/{f=0} f' "$install_dir/install.sh")"
check "install.sh embeds the canonical registry data" "$(cat "$install_dir/directives.tsv")" "$embedded_data"

lib_region() {
  awk '/^# >>> weave-router registry lib >>>$/{f=1;next} /^# <<< weave-router registry lib <<<$/{f=0} f' "$1"
}
embedded_lib="$(lib_region "$install_dir/install.sh")"
check "install.sh embeds the canonical registry helpers" \
  "$(lib_region "$install_dir/registry.sh")" "$embedded_lib"

# The standalone installer must actually resolve directives with no sibling
# files present — the exact situation of a `curl | sh` install. Run the real
# script from an empty directory and assert it installs the registry's set.
standalone="$work/standalone"
mkdir -p "$standalone/bin" "$standalone/home"
cp "$install_dir/install.sh" "$standalone/install.sh"
cp "$fake_bin/curl" "$standalone/bin/curl"
HOME="$standalone/home" PATH="$standalone/bin:$PATH" WEAVE_ROUTER_KEY=rk_test_key NO_COLOR=1 \
  bash "$standalone/install.sh" --codex --scope user --quiet --base-url http://127.0.0.1:9 >"$work/standalone.log" 2>&1 || true
if grep -qi 'registry.sh: No such file\|unbound variable\|command not found' "$work/standalone.log"; then
  no "the standalone installer runs without its sibling files" "no resolution errors" \
    "$(grep -im1 'registry.sh: No such file\|unbound variable\|command not found' "$work/standalone.log")"
else
  ok "the standalone installer runs without its sibling files"
fi

# uninstall.sh is served standalone too (the npm bin runs it directly, and it
# can be piped). Sourcing a sibling registry.sh would abort it under `set -e`
# before it removed anything.
cp "$install_dir/uninstall.sh" "$standalone/uninstall.sh"
# The cat is load-bearing: piping into `bash -s` is the install path under test.
# shellcheck disable=SC2002
( cd "$standalone" && cat uninstall.sh | HOME="$standalone/home" bash -s -- --claude --scope user ) \
  >"$work/standalone-uninstall.log" 2>&1 || true
if grep -qi 'registry.sh: No such file\|unbound variable\|command not found' "$work/standalone-uninstall.log"; then
  no "the standalone uninstaller runs without its sibling files" "no resolution errors" \
    "$(grep -im1 'registry.sh: No such file\|unbound variable\|command not found' "$work/standalone-uninstall.log")"
else
  ok "the standalone uninstaller runs without its sibling files"
fi

check "uninstall.sh embeds the canonical registry data" "$(cat "$install_dir/directives.tsv")" \
  "$(awk '/^WEAVE_REGISTRY_DATA=\$\(cat <<.WEAVE_REGISTRY_EOF.$/{f=1;next} /^WEAVE_REGISTRY_EOF$/{f=0} f' "$install_dir/uninstall.sh")"
check "uninstall.sh embeds the canonical registry helpers" \
  "$(lib_region "$install_dir/registry.sh")" "$(lib_region "$install_dir/uninstall.sh")"

# ---------- installs ----------

printf '\ninstalls\n'

# XDG_CONFIG_HOME is forwarded when set so opencode's destination resolves the
# same way the installer resolves it; `env -u` keeps it genuinely unset
# otherwise, matching a plain developer machine.
run_install() { # run_install <home> <target-flag> [extra args...]
  local home="$1"; shift
  env ${XDG_CONFIG_HOME:+XDG_CONFIG_HOME="$XDG_CONFIG_HOME"} \
    HOME="$home" PATH="$test_path" WEAVE_ROUTER_KEY="rk_test_key" NO_COLOR=1 \
    bash "$installer" "$@" --quiet --base-url http://127.0.0.1:9 >/dev/null 2>&1
}
run_uninstall() {
  local home="$1"; shift
  env ${XDG_CONFIG_HOME:+XDG_CONFIG_HOME="$XDG_CONFIG_HOME"} \
    HOME="$home" PATH="$test_path" NO_COLOR=1 \
    bash "$uninstaller" "$@" >/dev/null 2>&1
}
run_piped_uninstall() {
  local home="$1"; shift
  env ${XDG_CONFIG_HOME:+XDG_CONFIG_HOME="$XDG_CONFIG_HOME"} \
    HOME="$home" PATH="$test_path" NO_COLOR=1 \
    bash -s -- "$@" <"$uninstaller" >/dev/null 2>&1
}

installed_names() { # installed_names <dir>
  local f
  for f in "$1"/*.md; do
    [ -f "$f" ] || continue
    printf '%s\n' "$(basename "$f" .md)"
  done | sort | tr '\n' ' ' | sed 's/ $//'
}

# Claude Code, user scope: the installed wrapper set is exactly the registry's.
cc_home="$work/claude-user"; mkdir -p "$cc_home"
run_install "$cc_home" --claude --scope user
check "claude user install writes exactly the registry's commands" \
  "$(weave_registry_names claude | sort | tr '\n' ' ' | sed 's/ $//')" \
  "$(installed_names "$cc_home/.claude/commands")"
if [ -f "$cc_home/.claude/commands/rf.md.weave-router" ]; then
  ok "claude install records command ownership outside the prompt"
else
  no "claude install records command ownership outside the prompt" "sidecar" "missing"
fi
check "claude commands do not contain ownership markers" "" \
  "$(grep -rho '<!-- weave-router managed command:' "$cc_home/.claude/commands" || true)"

piped_claude_home="$work/claude-piped"; mkdir -p "$piped_claude_home"
run_install "$piped_claude_home" --claude --scope user
run_piped_uninstall "$piped_claude_home" --claude --scope user
check "piped uninstall removes markerless Claude commands" "" \
  "$(installed_names "$piped_claude_home/.claude/commands")"

# Reinstalling repairs a router-owned statusline after its permissions or file
# contents are damaged, while a same-named user script remains untouched.
cc_statusline="$cc_home/.weave/cc-statusline.sh"
cc_statusline_marker="$cc_statusline.weave-router"
if [ -f "$cc_statusline_marker" ]; then
  ok "fresh install records statusline ownership"
else
  no "fresh install records statusline ownership" "ownership marker" "missing"
fi
chmod 000 "$cc_statusline"
run_install "$cc_home" --claude --scope user
if [ -x "$cc_statusline" ] && grep -Fq 'Claude Code statusline for the Weave Router.' "$cc_statusline"; then
  ok "reinstall repairs a router-owned statusline with broken permissions"
else
  no "reinstall repairs a router-owned statusline with broken permissions" \
    "executable router statusline" "not repaired"
fi
mv "$cc_statusline" "$work/missing-cc-statusline.sh"
run_install "$cc_home" --claude --scope user
if [ -f "$cc_statusline" ]; then
  ok "reinstall recreates a missing router-owned statusline"
else
  no "reinstall recreates a missing router-owned statusline" "file recreated" "missing"
fi

custom_statusline_home="$work/claude-statusline-custom"; mkdir -p "$custom_statusline_home/.claude" "$custom_statusline_home/.weave"
printf '%s\n' '# user statusline' >"$custom_statusline_home/.weave/cc-statusline.sh"
chmod +x "$custom_statusline_home/.weave/cc-statusline.sh"
jq -n --arg command "$custom_statusline_home/.weave/cc-statusline.sh" \
  '{statusLine: {type: "command", command: $command}}' \
  >"$custom_statusline_home/.claude/settings.json"
run_install "$custom_statusline_home" --claude --scope user
check "install preserves a user-owned statusline at the conventional path" \
  "# user statusline" "$(cat "$custom_statusline_home/.weave/cc-statusline.sh")"
mv "$custom_statusline_home/.weave/cc-statusline.sh" "$work/missing-user-statusline.sh"
run_install "$custom_statusline_home" --claude --scope user
if [ -e "$custom_statusline_home/.weave/cc-statusline.sh" ]; then
  no "reinstall preserves a missing user-owned statusline" "file stays missing" "file recreated"
else
  ok "reinstall preserves a missing user-owned statusline"
fi
run_uninstall "$custom_statusline_home" --claude --scope user
check "uninstall preserves a user-owned statusline setting" \
  "$custom_statusline_home/.weave/cc-statusline.sh" \
  "$(jq -r '.statusLine.command' "$custom_statusline_home/.claude/settings.json")"

orphan_statusline_home="$work/claude-statusline-orphan"; mkdir -p "$orphan_statusline_home"
run_install "$orphan_statusline_home" --claude --scope user
jq --arg command "$orphan_statusline_home/.claude/custom-statusline.sh" \
  '.statusLine.command = $command' \
  "$orphan_statusline_home/.claude/settings.json" \
  >"$work/orphan-settings.json"
mv "$work/orphan-settings.json" "$orphan_statusline_home/.claude/settings.json"
run_uninstall "$orphan_statusline_home" --claude --scope user
check "uninstall preserves a replacement statusline setting" \
  "$orphan_statusline_home/.claude/custom-statusline.sh" \
  "$(jq -r '.statusLine.command' "$orphan_statusline_home/.claude/settings.json")"
if [ -e "$orphan_statusline_home/.weave/cc-statusline.sh" ]; then
  no "uninstall removes an orphaned router statusline script" "removed" "still present"
else
  ok "uninstall removes an orphaned router statusline script"
fi

missing_statusline_home="$work/claude-statusline-missing"; mkdir -p "$missing_statusline_home"
run_install "$missing_statusline_home" --claude --scope user
missing_statusline="$missing_statusline_home/.weave/cc-statusline.sh"
missing_statusline_marker="$missing_statusline.weave-router"
rm -f "$missing_statusline"
if [ -f "$missing_statusline_marker" ]; then
  ok "uninstall test leaves the router statusline ownership marker"
else
  no "uninstall test leaves the router statusline ownership marker" "ownership marker" "missing"
fi
run_uninstall "$missing_statusline_home" --claude --scope user
if [ -e "$missing_statusline_marker" ]; then
  no "uninstall removes an orphaned statusline ownership marker" "removed" "still present"
else
  ok "uninstall removes an orphaned statusline ownership marker"
fi
check "uninstall removes the missing router-owned statusline setting" "false" \
  "$(jq 'has("statusLine")' "$missing_statusline_home/.claude/settings.json")"

# opencode, user scope: the smaller registry subset, in the XDG commands dir.
# The installer honours XDG_CONFIG_HOME, so resolve the destination the same
# way rather than assuming $HOME/.config — CI runners set it.
oc_home="$work/opencode-user"; mkdir -p "$oc_home"
oc_xdg="$work/opencode-xdg"; mkdir -p "$oc_xdg"
XDG_CONFIG_HOME="$oc_xdg" run_install "$oc_home" --opencode --scope user
oc_cmds="$oc_xdg/opencode/commands"
check "opencode user install writes exactly the registry's commands" \
  "$(weave_registry_names opencode | sort | tr '\n' ' ' | sed 's/ $//')" \
  "$(installed_names "$oc_cmds")"
piped_opencode_home="$work/opencode-piped"; mkdir -p "$piped_opencode_home"
piped_opencode_xdg="$work/opencode-piped-xdg"; mkdir -p "$piped_opencode_xdg"
XDG_CONFIG_HOME="$piped_opencode_xdg" run_install "$piped_opencode_home" --opencode --scope user
XDG_CONFIG_HOME="$piped_opencode_xdg" run_piped_uninstall "$piped_opencode_home" --opencode --scope user
check "piped uninstall removes markerless opencode commands" "" \
  "$(installed_names "$piped_opencode_xdg/opencode/commands")"

# opencode must not receive the local-config toggles: it has no equivalent of
# the Claude settings.json the toggles flip.
absent=""
for name in router-off router-on router-status router-help; do
  [ -e "$oc_cmds/$name.md" ] && absent="$absent $name"
done
check "opencode gets no Claude-only local toggle" "" "$absent"

# Codex, user scope: skills (not prompt wrappers) for every prompt directive.
cx_home="$work/codex-user"; mkdir -p "$cx_home"
run_install "$cx_home" --codex --scope user
codex_skills="$(cd "$cx_home/.codex/skills" && ls -d */ 2>/dev/null | tr -d '/' | grep -vx build | sort | tr '\n' ' ' | sed 's/ $//')"
check "codex user install writes a skill per supported directive" \
  "disable-routing fm force-model force-parent list-models rf router-feedback router-help router-off router-on router-session router-status ufm unforce-model weave-subagents" "$codex_skills"
check "codex install writes no prompt wrappers" "" \
  "$(ls "$cx_home/.codex/prompts" 2>/dev/null | tr '\n' ' ' | sed 's/ $//')"

# A Codex skill cannot author a user message, so each one execs emit.sh, whose
# output carries the leading-space directive the router intercepts. Codex
# reserves `/…` for its own built-ins, so a bare slash never reaches the router.
for name in force-model force-parent unforce-model router-feedback fm ufm rf; do
  emit="$cx_home/.codex/skills/$name/scripts/emit.sh"
  case "$name" in
    fm) command=force-model ;; ufm) command=unforce-model ;; rf) command=router-feedback ;; *) command="$name" ;;
  esac
  if [ -x "$emit" ] && [ "$(bash "$emit" probe-arg)" = " /$command probe-arg" ] 2>/dev/null; then
    ok "codex \$$name emits a leading-space directive"
  elif [ -x "$emit" ] && [ "$(bash "$emit")" = " /$command" ] 2>/dev/null; then
    ok "codex \$$name emits a leading-space directive"
  else
    no "codex \$$name emits a leading-space directive" " /$command" "$( [ -x "$emit" ] && bash "$emit" probe-arg 2>&1 || echo 'no executable emit.sh')"
  fi
done

# Local-config toggles reach the installer's own verbs. A skill that names the
# wrong verb (or the wrong client) silently edits the wrong install, so pin the
# command each one shells out to.
for name in router-off:off router-on:on router-status:status; do
  skill_name="${name%%:*}"; verb="${name##*:}"
  skill="$cx_home/.codex/skills/$skill_name/SKILL.md"
  if grep -Fq "weave-router $verb --codex" "$skill"; then
    ok "codex \$$skill_name shells out to '$verb --codex'"
  else
    no "codex \$$skill_name shells out to '$verb --codex'" \
      "weave-router $verb --codex" "$(grep -m1 'weave-router' "$skill" || echo 'no weave-router call')"
  fi
done

# A skill may only advertise a $name the installer actually creates. Codex
# discovers skills by directory name, so telling the user to invoke an alias
# that was never installed advertises a command that cannot run.
bad_alias=""
for dir in "$cx_home"/.codex/skills/*/; do
  skill="$dir/SKILL.md"
  [ -f "$skill" ] || continue
  while IFS= read -r advertised; do
    [ -n "$advertised" ] || continue
    [ -d "$cx_home/.codex/skills/$advertised" ] \
      || bad_alias="$bad_alias $(basename "$dir"):\$$advertised"
  done < <(grep -oE '\$[a-z][a-z-]+' "$skill" | tr -d '$' | sort -u)
done
check "every \$name a Codex skill advertises is installed" "" "$bad_alias"

# jq is a hard requirement for the Claude/opencode/pi JSON merges, but Codex
# writes TOML and plain files — installing skills must not start needing it.
nojq_bin="$work/nojq"; mkdir -p "$nojq_bin"
cp "$fake_bin/curl" "$nojq_bin/curl"
# Wrappers keep Git Bash executables next to their DLLs on Windows.
for tool in bash cat sed awk grep mkdir rm cp mv chmod ls dirname basename date stat cmp printf tr head tail git mktemp rmdir wc sort uniq diff uname cygpath; do
  if src="$(type -P "$tool")"; then
    printf '#!/bin/bash\nexec %q "$@"\n' "$src" >"$nojq_bin/$tool"
    chmod +x "$nojq_bin/$tool"
  fi
done
if PATH="$nojq_bin" command -v jq >/dev/null 2>&1; then
  printf 'FAIL: jq is visible in the no-jq fixture\n' >&2
  exit 1
fi
nojq_home="$work/codex-nojq"; mkdir -p "$nojq_home"
HOME="$nojq_home" PATH="$nojq_bin" WEAVE_ROUTER_KEY="rk_test_key" NO_COLOR=1 \
  bash "$installer" --codex --scope user --quiet --base-url http://127.0.0.1:9 >/dev/null 2>&1 || true
if [ -f "$nojq_home/.codex/skills/force-model/SKILL.md" ]; then
  ok "codex installs its skills without jq on PATH"
else
  no "codex installs its skills without jq on PATH" "skills installed" "missing"
fi

cat >"$nojq_bin/curl" <<'CURL'
#!/usr/bin/env bash
set -eu
out="" url=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    -o) out="$2"; shift 2 ;;
    -X|-H|--header|-w|--max-time) shift 2 ;;
    http*) url="$1"; shift ;;
    *) shift ;;
  esac
done
case "$url" in
  */validate) printf '{}' >"$out" ;;
  */validate/funding/responses) printf '{"servable":true}' >"$out" ;;
  */v1/subscriptions/accounts)
    if [ -n "${STATUS_ACCOUNTS_STATUS:-}" ]; then
      printf '%s' "${STATUS_ACCOUNTS_BODY:-}" >"$out"
      printf '%s' "$STATUS_ACCOUNTS_STATUS"
      exit 0
    fi
    printf '%s' "${STATUS_ACCOUNTS:-[]}" >"$out" ;;
  *) exit 22 ;;
esac
printf '200'
CURL
if nojq_status="$(HOME="$nojq_home" PATH="$nojq_bin" WEAVE_ROUTER_KEY="rk_test_key" NO_COLOR=1 \
    bash "$installer" status --codex --scope user --non-interactive 2>&1)"; then
  ok "codex status exits successfully without jq"
else
  no "codex status exits successfully without jq" "exit 0" "$nojq_status"
fi
for expected in 'Codex        on' 'Subscriptions  details unavailable (jq not installed)'; do
  if [[ "$nojq_status" == *"$expected"* ]]; then
    ok "codex status without jq prints: $expected"
  else
    no "codex status without jq prints: $expected" "$expected" "$nojq_status"
  fi
done

assert_jq_subscription_status() {
  local accounts="$1" expected="$2" status
  if status="$(HOME="$nojq_home" PATH="$nojq_bin:$PATH" WEAVE_ROUTER_KEY="rk_test_key" NO_COLOR=1 \
      STATUS_ACCOUNTS="$accounts" bash "$installer" status --codex --scope user --non-interactive 2>&1)" &&
      [[ "$status" == *"$expected"* ]]; then
    ok "codex status with jq prints: $expected"
  else
    no "codex status with jq prints: $expected" "$expected with exit 0" "$status"
  fi
}
assert_jq_subscription_status '[]' 'Subscriptions  none enrolled'
assert_jq_subscription_status '[{"provider":"codex","external_account_id":"synthetic-account","enabled":true}]' \
  'codex  synthetic-account  enabled  ready'

assert_shared_key_subscription_status() {
  local status status_path="$1" status_body="$2"
  if status="$(HOME="$nojq_home" PATH="$status_path" WEAVE_ROUTER_KEY="rk_test_key" NO_COLOR=1 \
      STATUS_ACCOUNTS_STATUS=403 STATUS_ACCOUNTS_BODY="$status_body" \
      bash "$installer" status --codex --scope user --non-interactive 2>&1)" &&
      [[ "$status" == *'Subscriptions  not managed by this shared/team key'* ]] &&
      [[ "$status" != *"couldn't load them just now"* ]] &&
      [[ "$status" != *'HTTP 403'* ]]; then
    ok "shared-key status explains subscriptions are not available (PATH=$status_path)"
  else
    no "shared-key status explains subscriptions are not available" \
      'Subscriptions  not managed by this shared/team key without an HTTP 403 error' "$status"
  fi
}
assert_shared_key_subscription_status "$nojq_bin:$PATH" '{"error":"personal_identity_required"}'
assert_shared_key_subscription_status "$nojq_bin" '{ "error" : "personal_identity_required" }'

# Project scope renders the scope selector into the commands that shell out to
# this installer, so they flip this install rather than the user-scope one.
proj="$work/proj"; mkdir -p "$proj"; ( cd "$proj" && git init -q . )
proj_home="$work/claude-proj"; mkdir -p "$proj_home"
run_install "$proj_home" --claude --scope project --dir "$proj"
if grep -q -- "--dir $proj" "$proj/.claude/commands/router-off.md"; then
  ok "a --dir install bakes its own scope into the toggle commands"
else
  no "a --dir install bakes its own scope into the toggle commands" \
    "--dir $proj" "$(grep -m1 npx "$proj/.claude/commands/router-off.md")"
fi
check "no rendered command leaks the router key" "" \
  "$(grep -rl 'rk_test_key' "$proj/.claude/commands" 2>/dev/null | tr '\n' ' ' | sed 's/ $//')"

project_scope="$work/project-scope"
project_scope_home="$work/project-scope-home"
mkdir -p "$project_scope" "$project_scope_home"
git -C "$project_scope" init -q .
(cd "$project_scope" && run_install "$project_scope_home" --claude --scope project)
if [ -f "$project_scope/.claude/commands/fm.md.weave-router" ]; then
  ok "project command ownership is persisted alongside the wrapper"
else
  no "project command ownership is persisted alongside the wrapper" "sidecar" "missing"
fi
if grep -qF '.claude/commands/*.weave-router' "$project_scope/.gitignore" 2>/dev/null; then
  no "project command ownership is not gitignored" "no sidecar ignore" "ignored"
else
  ok "project command ownership is not gitignored"
fi

opencode_project_scope="$work/opencode-project-scope"
opencode_project_scope_home="$work/opencode-project-scope-home"
mkdir -p "$opencode_project_scope" "$opencode_project_scope_home"
git -C "$opencode_project_scope" init -q .
(cd "$opencode_project_scope" && run_install "$opencode_project_scope_home" --opencode --scope project)
if [ -f "$opencode_project_scope/.opencode/commands/fm.md.weave-router" ]; then
  ok "OpenCode project command ownership is persisted alongside the wrapper"
else
  no "OpenCode project command ownership is persisted alongside the wrapper" "sidecar" "missing"
fi
if grep -qF '.opencode/commands/*.weave-router' "$opencode_project_scope/.gitignore" 2>/dev/null; then
  no "OpenCode project command ownership is not gitignored" "no sidecar ignore" "ignored"
else
  ok "OpenCode project command ownership is not gitignored"
fi

# Re-installing refreshes in place rather than duplicating.
before="$(installed_names "$cc_home/.claude/commands")"
run_install "$cc_home" --claude --scope user
check "a re-install leaves the same command set" "$before" "$(installed_names "$cc_home/.claude/commands")"

# ---------- ownership and uninstall ----------

printf '\nownership\n'

# A same-named file the user owns is never overwritten, and never removed.
printf '%s\n' 'my own wrapper' >"$cc_home/.claude/commands/rf.md"
run_install "$cc_home" --claude --scope user
check "install preserves a user-owned Claude command" "my own wrapper" \
  "$(cat "$cc_home/.claude/commands/rf.md")"

# Wrappers written before ownership markers existed carry none. One whose body
# still matches what this installer writes is ours from an older version, so an
# upgrade must adopt it — otherwise it is never refreshed and never uninstalled.
sidecar_upgrade_home="$work/claude-sidecar-upgrade"; mkdir -p "$sidecar_upgrade_home"
run_install "$sidecar_upgrade_home" --claude --scope user
stale_body=$'---\ndescription: stale force-model wrapper.\n---\n\n/force-model $ARGUMENTS'
printf '%s\n' "$stale_body" >"$sidecar_upgrade_home/.claude/commands/fm.md"
printf 'weave-router managed command: fm\n%s\n' "$stale_body" \
  >"$sidecar_upgrade_home/.claude/commands/fm.md.weave-router"
run_install "$sidecar_upgrade_home" --claude --scope user
check "an owned wrapper with a changed body is refreshed" \
  "$(cat "$install_dir/commands/fm.md")" "$(cat "$sidecar_upgrade_home/.claude/commands/fm.md")"

legacy_home="$work/claude-legacy"; mkdir -p "$legacy_home/.claude/commands"
legacy_body="$(sed 's/{{SCOPE}}//g' "$install_dir/commands/fm.md")"
printf '%s\n' "$legacy_body" >"$legacy_home/.claude/commands/fm.md"
printf '%s\n' 'MY OWN CUSTOM WRAPPER' >"$legacy_home/.claude/commands/rf.md"
run_install "$legacy_home" --claude --scope user
check "an upgrade adopts an unmarked wrapper it previously wrote" "$legacy_body" \
  "$(cat "$legacy_home/.claude/commands/fm.md")"
check "an upgrade does not add an ownership marker to the wrapper" "" \
  "$(grep -F '<!-- weave-router managed command:' "$legacy_home/.claude/commands/fm.md" || true)"
check "an upgrade still leaves a genuinely user-authored command alone" "MY OWN CUSTOM WRAPPER" \
  "$(cat "$legacy_home/.claude/commands/rf.md")"

# Having adopted it, uninstall must now clean it up rather than strand it.
run_uninstall "$legacy_home" --claude --scope user
check "uninstall removes a wrapper adopted from a pre-marker install" "rf" \
  "$(installed_names "$legacy_home/.claude/commands")"

printf '%s\n' 'my own opencode wrapper' >"$oc_cmds/fm.md"
XDG_CONFIG_HOME="$oc_xdg" run_install "$oc_home" --opencode --scope user
check "install preserves a user-owned opencode command" "my own opencode wrapper" \
  "$(cat "$oc_cmds/fm.md")"

# A symlinked destination in a project-scope install is refused outright: the
# repo is attacker-controlled and the write would follow the link out of it.
sym="$work/sym"; mkdir -p "$sym/.claude/commands"; ( cd "$sym" && git init -q . )
ln -sf /etc/passwd "$sym/.claude/commands/fm.md"
sym_home="$work/claude-sym"; mkdir -p "$sym_home"
if run_install "$sym_home" --claude --scope project --dir "$sym"; then
  no "a symlinked command destination is refused" "install refuses" "install succeeded"
else
  ok "a symlinked command destination is refused"
fi
check "the symlink target is left untouched" "/etc/passwd" "$(readlink "$sym/.claude/commands/fm.md")"

printf '\nuninstall\n'

run_uninstall "$cc_home" --claude --scope user
check "uninstall removes every command it owns" "rf" "$(installed_names "$cc_home/.claude/commands")"
check "uninstall preserves the user-owned command's contents" "my own wrapper" \
  "$(cat "$cc_home/.claude/commands/rf.md")"
if [ -e "$cc_home/.weave/cc-statusline.sh" ]; then
  no "uninstall removes the router-owned statusline" "removed" "still present"
else
  ok "uninstall removes the router-owned statusline"
fi
if [ -e "$cc_statusline_marker" ]; then
  no "uninstall removes the statusline ownership marker" "removed" "still present"
else
  ok "uninstall removes the statusline ownership marker"
fi
check "uninstall removes the router-owned statusline setting" "false" \
  "$(jq 'has("statusLine")' "$cc_home/.claude/settings.json")"

XDG_CONFIG_HOME="$oc_xdg" run_uninstall "$oc_home" --opencode --scope user
check "uninstall removes every opencode command it owns" "fm" \
  "$(installed_names "$oc_cmds")"

run_uninstall "$cx_home" --codex --scope user
check "uninstall removes every Codex skill it owns" "" \
  "$(cd "$cx_home/.codex" 2>/dev/null && ls -d skills/*/ 2>/dev/null | tr -d '/' | sed 's|skills||' | tr '\n' ' ' | sed 's/ $//')"

if [ -d "$cx_home/.codex/skills" ]; then
  no "uninstall drops the skills dir once it is empty" "removed" "left behind"
else
  ok "uninstall drops the skills dir once it is empty"
fi

# An unrelated skill must keep the directory alive.
keep_home="$work/codex-keep"; mkdir -p "$keep_home"
run_install "$keep_home" --codex --scope user
mkdir -p "$keep_home/.codex/skills/my-own-skill"
printf '%s\n' 'user skill' >"$keep_home/.codex/skills/my-own-skill/SKILL.md"
run_uninstall "$keep_home" --codex --scope user
check "uninstall keeps a skills dir that still holds a user skill" "user skill" \
  "$(cat "$keep_home/.codex/skills/my-own-skill/SKILL.md" 2>/dev/null)"

# A symlinked skills/ or per-skill dir must not be followed: the marker check
# and rm would otherwise reach a file outside the Codex tree entirely.
sym_skills="$work/sym-skills"
mkdir -p "$sym_skills/home/.codex" "$sym_skills/external/force-model"
printf '%s\n' '<!-- weave-router managed force-model skill -->' \
  >"$sym_skills/external/force-model/SKILL.md"
ln -s "$sym_skills/external" "$sym_skills/home/.codex/skills"
run_uninstall "$sym_skills/home" --codex --scope user
if [ -f "$sym_skills/external/force-model/SKILL.md" ]; then
  ok "uninstall does not delete through a symlinked Codex skills dir"
else
  no "uninstall does not delete through a symlinked Codex skills dir" \
    "external file preserved" "deleted through the symlink"
fi

sym_one="$work/sym-one"
mkdir -p "$sym_one/home/.codex/skills" "$sym_one/external/force-model"
printf '%s\n' '<!-- weave-router managed force-model skill -->' \
  >"$sym_one/external/force-model/SKILL.md"
ln -s "$sym_one/external/force-model" "$sym_one/home/.codex/skills/force-model"
run_uninstall "$sym_one/home" --codex --scope user
if [ -f "$sym_one/external/force-model/SKILL.md" ]; then
  ok "uninstall does not delete through a symlinked per-skill dir"
else
  no "uninstall does not delete through a symlinked per-skill dir" \
    "external file preserved" "deleted through the symlink"
fi

# Re-installing/updating cleans up retired router-models & models commands (Claude)
# and router-models skill (Codex), while leaving user-owned or customized files untouched.
retire_cc="$work/retire-cc"
mkdir -p "$retire_cc/.claude/commands"
cat >"$retire_cc/.claude/commands/router-models.md" <<'EOF'
---
description: Pick models.
---
npx --package @weave-os/router@latest -y -- weave-router models --claude
EOF
printf 'weave-router managed command: router-models\n%s\n' "$(cat "$retire_cc/.claude/commands/router-models.md")" \
  >"$retire_cc/.claude/commands/router-models.md.weave-router"
# Unmarked pre-sidecar shipped models.md (with project scope suffix).
cat >"$retire_cc/.claude/commands/models.md" <<'EOF'
---
description: Alias for /router-models — list the models the Weave Router may route to, and turn them on or off.
argument-hint: [model or provider to enable/disable]
allowed-tools: Bash(npx:*)
---

Show me which models this installation lets the Weave Router pick from, and
change that selection when I ask. This is the same list — and the same stored
setting — as the checkboxes on the router dashboard's settings page.

Start by running:

`(cd "${HOME:?}" && WEAVE_SESSION_DIR="$OLDPWD" npx --prefix "$HOME" --ignore-scripts --package @weave-os/router@latest -y -- sh -c 'cd "$WEAVE_SESSION_DIR" && exec weave-router "$@"' weave-router models --claude --scope project)`

That prints every deployed model grouped by provider, with `[x]` for models the
router may pick and `[ ]` for models it may not. Present it back to me as a
compact checklist in that same `[x]` / `[ ]` form, keeping the provider
grouping and the exact model ids — I select models by id.

Then:

- If I named models or providers in `$ARGUMENTS`, work out whether I want them
  on or off from how I phrased it, and apply it with
  `(cd "${HOME:?}" && WEAVE_SESSION_DIR="$OLDPWD" npx --prefix "$HOME" --ignore-scripts --package @weave-os/router@latest -y -- sh -c 'cd "$WEAVE_SESSION_DIR" && exec weave-router "$@"' weave-router models enable <id>... --claude --scope project)` or
  `(cd "${HOME:?}" && WEAVE_SESSION_DIR="$OLDPWD" npx --prefix "$HOME" --ignore-scripts --package @weave-os/router@latest -y -- sh -c 'cd "$WEAVE_SESSION_DIR" && exec weave-router "$@"' weave-router models disable <id>... --claude --scope project)` (add
  `providers` before `enable`/`disable` to switch a whole provider). Several
  ids can go in one call. Then re-run the list and show me the result.
- If I named nothing, stop after the list and ask which ones I want to change.
  Don't change anything I didn't ask for.

Other things I might ask for:

- Rank models by preference:
  `(cd "${HOME:?}" && WEAVE_SESSION_DIR="$OLDPWD" npx --prefix "$HOME" --ignore-scripts --package @weave-os/router@latest -y -- sh -c 'cd "$WEAVE_SESSION_DIR" && exec weave-router "$@"' weave-router models prefer <id> <id>... --claude --scope project)` (order
  matters), or `(cd "${HOME:?}" && WEAVE_SESSION_DIR="$OLDPWD" npx --prefix "$HOME" --ignore-scripts --package @weave-os/router@latest -y -- sh -c 'cd "$WEAVE_SESSION_DIR" && exec weave-router "$@"' weave-router models prefer clear --claude --scope project)` to
  drop the ranking.
- Providers only: `(cd "${HOME:?}" && WEAVE_SESSION_DIR="$OLDPWD" npx --prefix "$HOME" --ignore-scripts --package @weave-os/router@latest -y -- sh -c 'cd "$WEAVE_SESSION_DIR" && exec weave-router "$@"' weave-router models providers --claude --scope project)`.

If the command reports that this router doesn't expose model selection, that's
a Weave-hosted router: model selection belongs to the whole organization there,
so tell me to change it at https://app.weaveos.com/organization/settings/weave-router/models —
don't try to work around it. Its listing carries no on/off state, so present it
as a plain list; don't infer which models are enabled.

Disabling a model takes effect on the router's next routing decision; no
restart is needed.
EOF
run_install "$retire_cc" --claude --scope user
check "re-install removes retired Claude router-models.md" "no" \
  "$([ -e "$retire_cc/.claude/commands/router-models.md" ] && echo yes || echo no)"
check "re-install removes retired Claude router-models.md.weave-router" "no" \
  "$([ -e "$retire_cc/.claude/commands/router-models.md.weave-router" ] && echo yes || echo no)"
check "re-install removes retired Claude models.md" "no" \
  "$([ -e "$retire_cc/.claude/commands/models.md" ] && echo yes || echo no)"

# User-owned or customized /router-models and /models commands are preserved
# even if they invoke the router CLI.
retire_cc_user="$work/retire-cc-user"
mkdir -p "$retire_cc_user/.claude/commands"
cat >"$retire_cc_user/.claude/commands/router-models.md" <<'EOF'
---
description: Customized router-models command.
---
npx --package @weave-os/router@latest -y -- weave-router models --claude
# user edit
EOF
printf 'weave-router managed command: router-models\noriginal body\n' \
  >"$retire_cc_user/.claude/commands/router-models.md.weave-router"
cat >"$retire_cc_user/.claude/commands/models.md" <<'EOF'
---
description: My own models command.
---
npx --package @weave-os/router@latest -y -- weave-router models --claude
EOF
run_install "$retire_cc_user" --claude --scope user
check "re-install preserves a customized router-models.md with mismatched sidecar" "yes" \
  "$([ -f "$retire_cc_user/.claude/commands/router-models.md" ] && echo yes || echo no)"
check "re-install preserves a user-owned models.md even if it mentions the CLI" "yes" \
  "$([ -f "$retire_cc_user/.claude/commands/models.md" ] && echo yes || echo no)"
run_uninstall "$retire_cc_user" --claude --scope user
check "uninstall preserves a customized router-models.md with mismatched sidecar" "yes" \
  "$([ -f "$retire_cc_user/.claude/commands/router-models.md" ] && echo yes || echo no)"
check "uninstall preserves a user-owned models.md even if it mentions the CLI" "yes" \
  "$([ -f "$retire_cc_user/.claude/commands/models.md" ] && echo yes || echo no)"

# Codex re-install removes retired router-models skill while keeping a user-owned one,
# and Codex uninstall preserves a user-authored prompts/router-help.md.
retire_cx="$work/retire-cx"
mkdir -p "$retire_cx/.codex/skills/router-models" "$retire_cx/.codex/prompts"
printf '%s\n' '<!-- weave-router managed router-models skill -->' \
  >"$retire_cx/.codex/skills/router-models/SKILL.md"
printf '%s\n' 'user custom router-help prompt' \
  >"$retire_cx/.codex/prompts/router-help.md"
run_install "$retire_cx" --codex --scope user
check "re-install removes retired Codex router-models skill" "no" \
  "$([ -e "$retire_cx/.codex/skills/router-models" ] && echo yes || echo no)"
run_uninstall "$retire_cx" --codex --scope user
check "uninstall preserves user-authored Codex prompts/router-help.md" "yes" \
  "$([ -f "$retire_cx/.codex/prompts/router-help.md" ] && echo yes || echo no)"

retire_cx_user="$work/retire-cx-user"
mkdir -p "$retire_cx_user/.codex/skills/router-models"
printf '%s\n' 'My own router-models skill' \
  >"$retire_cx_user/.codex/skills/router-models/SKILL.md"
run_install "$retire_cx_user" --codex --scope user
check "re-install preserves a user-owned Codex router-models skill" "yes" \
  "$([ -f "$retire_cx_user/.codex/skills/router-models/SKILL.md" ] && echo yes || echo no)"

printf '\n%d passed, %d failed\n' "$pass" "$fail"
[ "$fail" -eq 0 ]
