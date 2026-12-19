#!/usr/bin/env bash
# Regression tests for the Hermes Agent install and uninstall lifecycle:
# --hermes adds a `weave` custom provider through `hermes config`, parks the
# profile's previous model, and --uninstall --hermes puts it back.

set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
installer="$script_dir/../install.sh"
uninstaller="$script_dir/../uninstall.sh"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
home="$work/home"
fake_bin="$work/bin"
mkdir -p "$home" "$fake_bin"
cat >"$fake_bin/curl" <<'FAKE_CURL'
#!/usr/bin/env bash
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
# A stand-in for `hermes config`: config.yaml holds JSON here, which is all the
# installer needs, since it never reads or writes the file itself.
cat >"$fake_bin/hermes" <<FAKE_HERMES
#!/usr/bin/env bash
set -euo pipefail
printf '%s\\n' "\$*" >>"$work/hermes-argv.log"
hermes_home="\${HERMES_HOME:-\$HOME/.hermes}"
[ -z "\${FAKE_HERMES_PIN_HOME:-}" ] || hermes_home="\$FAKE_HERMES_PIN_HOME"
dir="\$hermes_home"
if [ "\${1:-}" = --profile ]; then
  [ -d "\$hermes_home/profiles/\$2" ] || { echo "no such profile: \$2" >&2; exit 1; }
  dir="\$hermes_home/profiles/\$2"; shift 2
fi
[ "\${1:-}" = config ] || exit 64
cfg="\$dir/config.yaml"
[ -s "\$cfg" ] || printf '{}\\n' >"\$cfg"
path_of() { jq -cn --arg k "\$1" '\$k | split(".")'; }
if [ "\${FAKE_HERMES_FAIL:-}" = "\$2 \${3:-}" ]; then exit 1; fi
case "\$2" in
  path) printf '%s\\n' "\${FAKE_HERMES_PIN_CONFIG:-\$cfg}" ;;
  env-path) printf '%s\\n' "\${FAKE_HERMES_PIN_ENV:-\$dir/.env}" ;;
  get)
    value="\$(jq -r --argjson p "\$(path_of "\$3")" 'getpath(\$p) // empty | if type == "object" then tojson else . end' "\$cfg")"
    [ -n "\$value" ] || { echo "Config key not set: \$3"; exit 1; }
    printf '%s\\n' "\$value"
    ;;
  set)
    case "\$3" in [A-Z]*) echo "the installer must not pass a key on the command line" >&2; exit 65 ;; esac
    if printf '%s' "\$4" | jq -e 'type == "object"' >/dev/null 2>&1; then v="\$4"; else v="\$(jq -cn --arg v "\$4" '\$v')"; fi
    jq --argjson p "\$(path_of "\$3")" --argjson v "\$v" 'setpath(\$p; \$v)' "\$cfg" >"\$cfg.tmp" && mv "\$cfg.tmp" "\$cfg"
    ;;
  unset)
    if ! jq -e --argjson p "\$(path_of "\$3")" 'getpath(\$p) != null' "\$cfg" >/dev/null; then
      echo "Config key not set: \$3" >&2; exit 1
    fi
    jq --argjson p "\$(path_of "\$3")" 'delpaths([\$p])' "\$cfg" >"\$cfg.tmp" && mv "\$cfg.tmp" "\$cfg"
    ;;
  *) exit 64 ;;
esac
FAKE_HERMES
chmod +x "$fake_bin/curl" "$fake_bin/hermes"
test_path="$fake_bin:$PATH"
# A PATH holding every tool this suite needs but no `hermes`, so the
# missing-Hermes assertions don't depend on what the host happens to have.
no_hermes_bin="$work/no-hermes-bin"
mkdir -p "$no_hermes_bin"
printf '%s\n' "$test_path" | tr ':' '\n' | while IFS= read -r tool_dir; do
  [ -d "$tool_dir" ] || continue
  for entry in "$tool_dir"/*; do
    [ -x "$entry" ] || continue
    name="${entry##*/}"
    [ "$name" = hermes ] && continue
    [ -e "$no_hermes_bin/$name" ] || ln -s "$entry" "$no_hermes_bin/$name"
  done
done
[ -e "$no_hermes_bin/hermes" ] && fail "the isolated PATH still has a hermes"
hh="$home/.hermes"
cfg="$hh/config.yaml"
env_file="$hh/.env"
parked="$hh/.weave-router-parked"

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

run() {
  env -u WEAVE_ROUTER_KEY -u HERMES_HOME -u FAKE_HERMES_PIN_HOME HOME="$home" PATH="$test_path" NO_COLOR=1 "$@"
}

install_with_key() {
  local key="$1"; shift
  run env WEAVE_ROUTER_KEY="$key" bash "$installer" --hermes --quiet --non-interactive \
    --base-url http://127.0.0.1:9 --email dev@example.com "$@"
}

get() { jq -r "$2" "$1"; }

seed_profile() {
  mkdir -p "$1"
  printf '%s\n' '{"model":{"provider":"nvidia","default":"z-ai/glm-5.3-flash"},"fallback_providers":[{"provider":"openrouter","model":"m"}],"providers":{"mine":{"api":"https://example.invalid/v1"}}}' >"$1/config.yaml"
  printf '%s\n' 'NVIDIA_API_KEY=nv-keep' 'export OTHER=1' >"$1/.env"
}

# --dir confines both Hermes-reported paths after resolving parent directories.
path_box="$work/path-box"
path_home="$path_box/.hermes"
seed_profile "$path_home"
mkdir -p "$path_box/other"
ln -s "$path_box/other" "$path_home/linked"
for other_dir in "$path_home/linked" "$path_home/../other"; do
  for reported_path in "FAKE_HERMES_PIN_CONFIG=$other_dir/config.yaml" "FAKE_HERMES_PIN_ENV=$other_dir/.env"; do
    for script in "$installer" "$uninstaller"; do
      flags=(--hermes --dir "$path_box")
      if [ "$script" = "$installer" ]; then
        flags+=(--quiet --non-interactive --base-url http://127.0.0.1:9)
      fi
      run env "$reported_path" WEAVE_ROUTER_KEY=rk_test bash "$script" "${flags[@]}" >"$work/path.out" 2>&1 \
        && fail "${script##*/} accepted out-of-profile $reported_path"
      grep -q 'outside the --dir sandbox' "$work/path.out" || fail "missing path refusal: $(cat "$work/path.out")"
    done
  done
done

seed_profile "$hh"

# A failure on either config write must leave enough state to retry the pair.
for operation in set unset; do
  for field in model.default model.provider; do
    retry_dir="$hh/profiles/retry"
    seed_profile "$retry_dir"
    if [ "$operation" = unset ]; then
      printf '{}\n' >"$retry_dir/config.yaml"
    fi
    install_with_key rk_retry --profile retry >/dev/null 2>&1 || fail "retry fixture install failed"
    run env FAKE_HERMES_FAIL="$operation $field" bash "$uninstaller" --hermes --profile retry >/dev/null 2>&1 \
      && fail "uninstall ignored a failed $operation $field"
    [ -f "$retry_dir/.weave-router-parked" ] || fail "lost parked model after failed $operation $field"
    run bash "$uninstaller" --hermes --profile retry >/dev/null 2>&1 || fail "uninstall retry failed"
    if [ "$operation" = set ]; then
      [ "$(get "$retry_dir/config.yaml" '.model | [.provider,.default] | join(" ")')" = "nvidia z-ai/glm-5.3-flash" ] || fail "retry lost the saved model after failed $operation $field"
    else
      [ "$(get "$retry_dir/config.yaml" '.model | has("provider") or has("default")')" = false ] || fail "retry left a router model after failed $operation $field"
    fi
    [ ! -f "$retry_dir/.weave-router-parked" ] || fail "retry left the parked model"
  done
done

# --- install ---
install_with_key rk_hermes_one >/dev/null 2>&1 || fail "install failed"
[ "$(get "$cfg" .providers.weave.api)" = "http://127.0.0.1:9/v1" ] || fail "provider api: $(cat "$cfg")"
[ "$(get "$cfg" .providers.weave.key_env)" = "WEAVE_ROUTER_API_KEY" ] || fail "key_env missing"
[ "$(get "$cfg" .providers.weave.transport)" = "chat_completions" ] || fail "transport missing"
[ "$(get "$cfg" '.providers.weave.extra_headers["X-Weave-Model-Passthrough"]')" = "1" ] || fail "passthrough header missing"
[ "$(get "$cfg" '.providers.weave.extra_headers["X-App"]')" = "hermes" ] || fail "X-App header missing"
[ "$(get "$cfg" .model.provider)" = "custom:weave" ] || fail "model.provider not custom:weave"
[ "$(get "$cfg" .model.default)" = "auto" ] || fail "model.default not auto"
[ "$(get "$cfg" .providers.mine.api)" = "https://example.invalid/v1" ] || fail "another provider was changed"
[ "$(get "$cfg" '.fallback_providers | length')" = "1" ] || fail "fallback_providers were changed"
[ "$(sed -n 's/^WEAVE_ROUTER_API_KEY=//p' "$env_file")" = "rk_hermes_one" ] || fail "key not in .env: $(cat "$env_file")"
grep -qx 'NVIDIA_API_KEY=nv-keep' "$env_file" || fail "another .env line was lost"
grep -qx 'export OTHER=1' "$env_file" || fail "another .env line was lost"
[ "$(stat -c %a "$env_file" 2>/dev/null || stat -f %Lp "$env_file")" = "600" ] || fail ".env is not 0600"
grep -q rk_hermes "$work/hermes-argv.log" && fail "router key passed on a hermes command line"
[ "$(cat "$parked")" = "$(printf 'model.provider=nvidia\nmodel.default=z-ai/glm-5.3-flash\nrouter.default=auto')" ] || fail "parked model: $(cat "$parked")"

# --- re-run rotates the key and keeps the original parked model ---
install_with_key rk_hermes_two >/dev/null 2>&1 || fail "re-install failed"
[ "$(grep -c '^WEAVE_ROUTER_API_KEY=' "$env_file")" = "1" ] || fail "re-install duplicated the key line"
[ "$(sed -n 's/^WEAVE_ROUTER_API_KEY=//p' "$env_file")" = "rk_hermes_two" ] || fail "re-install did not rotate the key"
grep -qx 'model.provider=nvidia' "$parked" || fail "re-install overwrote the parked model with the router's"

# --- update reuses the installed key and endpoint ---
run bash "$installer" --update --hermes --quiet --non-interactive >/dev/null 2>&1 || fail "update failed"
[ "$(sed -n 's/^WEAVE_ROUTER_API_KEY=//p' "$env_file")" = "rk_hermes_two" ] || fail "update lost the key"
[ "$(get "$cfg" .providers.weave.api)" = "http://127.0.0.1:9/v1" ] || fail "update lost the endpoint"

# --- update never guesses the endpoint after a failed read ---
# An empty read would send update to the hosted default and quietly retarget
# a self-hosted install.
run env FAKE_HERMES_FAIL="get providers.weave.api" bash "$installer" --update --hermes --quiet --non-interactive \
  >/dev/null 2>&1 && fail "update succeeded without reading the installed endpoint"
[ "$(get "$cfg" .providers.weave.api)" = "http://127.0.0.1:9/v1" ] || fail "update retargeted the endpoint after a failed read: $(get "$cfg" .providers.weave.api)"

# --- off / on ---
toggle() { run bash "$installer" "$1" --hermes --quiet --non-interactive "${@:2}" >/dev/null 2>&1; }
toggle off || fail "off failed"
[ "$(get "$cfg" .model.provider)" = "nvidia" ] || fail "off did not restore the direct provider: $(cat "$cfg")"
[ "$(get "$cfg" .model.default)" = "z-ai/glm-5.3-flash" ] || fail "off did not restore the direct model"
[ "$(get "$cfg" .providers.weave.api)" = "http://127.0.0.1:9/v1" ] || fail "off removed the weave provider"
grep -q '^WEAVE_ROUTER_API_KEY=rk_hermes_two$' "$env_file" || fail "off removed the key"
toggle off || fail "a second off failed"
[ "$(get "$cfg" .model.provider)" = "nvidia" ] || fail "a second off changed the model"
run env HERMES_HOME="$hh" hermes config set model.default other/model >/dev/null
toggle on || fail "on failed"
[ "$(get "$cfg" .model.provider)" = "custom:weave" ] || fail "on did not select the router"
[ "$(get "$cfg" .model.default)" = "auto" ] || fail "on did not restore the router model"
toggle off || fail "off after on failed"
[ "$(get "$cfg" .model.default)" = "other/model" ] || fail "off forgot the model picked while off"
run env HERMES_HOME="$hh" hermes config set model.default z-ai/glm-5.3-flash >/dev/null
toggle on || fail "second on failed"
[ "$(get "$cfg" .model.provider)" = "custom:weave" ] || fail "second on did not select the router"
grep -qx 'model.provider=nvidia' "$parked" || fail "on/off lost the direct provider: $(cat "$parked")"
grep -qx 'model.default=z-ai/glm-5.3-flash' "$parked" || fail "on/off lost the direct model: $(cat "$parked")"

# --- refusals ---
run bash "$installer" --hermes --scope project --non-interactive --base-url http://127.0.0.1:9 >/dev/null 2>&1 \
  && fail "--scope project was accepted"
run bash "$installer" status --hermes >/dev/null 2>&1 && fail "status --hermes was accepted"
run bash "$installer" --codex --profile wizard --non-interactive >/dev/null 2>&1 && fail "--profile was accepted without --hermes"
install_with_key rk_x --profile '../x' >/dev/null 2>&1 && fail "a path-like profile name was accepted"
install_with_key rk_x --profile ghost >/dev/null 2>&1 && fail "a missing profile was accepted"
run env WEAVE_ROUTER_KEY=rk_x PATH="$no_hermes_bin" bash "$installer" --hermes --quiet \
  --non-interactive --base-url http://127.0.0.1:9 >"$work/nohermes.out" 2>&1 && fail "install without hermes succeeded"
grep -q 'hermes is required' "$work/nohermes.out" || fail "missing-hermes message: $(cat "$work/nohermes.out")"

# --- a hand-written weave provider is replaced with a warning ---
seed_profile "$hh/profiles/handmade"
jq '.providers.weave = {"api":"https://old.invalid/v1"}' "$hh/profiles/handmade/config.yaml" >"$work/h.json"
mv "$work/h.json" "$hh/profiles/handmade/config.yaml"
install_with_key rk_hand --profile handmade >"$work/hand.out" 2>&1 || fail "install over a hand-written provider failed"
grep -q 'Replacing the existing providers.weave' "$work/hand.out" || fail "no warning before replacing providers.weave: $(cat "$work/hand.out")"
[ "$(get "$hh/profiles/handmade/config.yaml" .providers.weave.api)" = "http://127.0.0.1:9/v1" ] || fail "hand-written provider not replaced"
install_with_key rk_hand --profile handmade >"$work/hand2.out" 2>&1 || fail "re-install failed"
grep -q 'Replacing the existing' "$work/hand2.out" && fail "re-install warned about its own provider"

# --- --profile targets that profile only ---
seed_profile "$hh/profiles/wizard"
default_before="$(cat "$cfg")"
install_with_key rk_wizard --profile wizard >/dev/null 2>&1 || fail "--profile install failed"
[ "$(get "$hh/profiles/wizard/config.yaml" .model.provider)" = "custom:weave" ] || fail "--profile did not configure the profile"
[ "$(sed -n 's/^WEAVE_ROUTER_API_KEY=//p' "$hh/profiles/wizard/.env")" = "rk_wizard" ] || fail "--profile key not in the profile .env"
[ "$(cat "$cfg")" = "$default_before" ] || fail "--profile changed the default profile"
[ -f "$hh/profiles/wizard/.weave-router-parked" ] || fail "--profile did not park the profile's model"

# --- --dir sandbox, and a hermes that ignores HERMES_HOME ---
sandbox="$work/sandbox"
mkdir -p "$sandbox"
install_with_key rk_sandbox --dir "$sandbox" >/dev/null 2>&1 || fail "--dir install failed"
[ "$(get "$sandbox/.hermes/config.yaml" .model.provider)" = "custom:weave" ] || fail "--dir did not configure the sandbox"
[ "$(cat "$cfg")" = "$default_before" ] || fail "--dir changed the real HERMES_HOME"
pinned="$work/pinned-home"
mkdir -p "$pinned"
run env FAKE_HERMES_PIN_HOME="$pinned" WEAVE_ROUTER_KEY=rk_x bash "$installer" --hermes --quiet --non-interactive \
  --base-url http://127.0.0.1:9 --dir "$work/sandbox2" >/dev/null 2>&1 && fail "install wrote outside the --dir sandbox"
[ ! -e "$pinned/config.yaml" ] || [ "$(jq -r '.providers.weave // empty' "$pinned/config.yaml")" = "" ] \
  || fail "a pinned-home hermes got the router config"
if [ -f "$pinned/.env" ] && grep -q '^WEAVE_ROUTER_API_KEY=' "$pinned/.env"; then
  fail "a pinned-home hermes got the router key"
fi
[ ! -e "$pinned/.weave-router-parked" ] || fail "a pinned-home hermes got the parked model"

# a hermes whose .env path escapes the sandbox is refused on both sides
pin_env_dir="$work/pinned-env"
mkdir -p "$pin_env_dir"
run env FAKE_HERMES_PIN_ENV="$pin_env_dir/.env" WEAVE_ROUTER_KEY=rk_x bash "$installer" --hermes --quiet \
  --non-interactive --base-url http://127.0.0.1:9 --dir "$work/sandbox3" >/dev/null 2>&1 \
  && fail "install wrote an .env path outside the --dir sandbox"
[ ! -e "$pin_env_dir/.env" ] || fail "install wrote an .env outside the --dir sandbox"
run env FAKE_HERMES_PIN_ENV="$pin_env_dir/.env" bash "$uninstaller" --hermes --dir "$work/sandbox2" >/dev/null 2>&1 \
  && fail "uninstall edited an .env path outside the --dir sandbox"
[ ! -e "$pin_env_dir/.env" ] || fail "uninstall wrote an .env outside the --dir sandbox"

# a symlinked HERMES_HOME is refused instead of edited through
linked_home="$work/linked-home"
seed_profile "$linked_home"
run env WEAVE_ROUTER_KEY=rk_link HERMES_HOME="$linked_home" bash "$installer" --hermes --quiet \
  --non-interactive --base-url http://127.0.0.1:9 >/dev/null 2>&1 || fail "install into a seeded home failed"
ln -s "$linked_home" "$work/linked-home-link"
run env HERMES_HOME="$work/linked-home-link" bash "$uninstaller" --hermes >/dev/null 2>&1 \
  && fail "uninstall followed a symlinked HERMES_HOME"
grep -q '^WEAVE_ROUTER_API_KEY=' "$linked_home/.env" || fail "the symlink refusal still removed the key"
[ -f "$linked_home/.weave-router-parked" ] || fail "the symlink refusal still removed the parked model"
run env HERMES_HOME="$linked_home" bash "$uninstaller" --hermes >/dev/null 2>&1 || fail "uninstalling the real home failed"

# a bare --uninstall without hermes on PATH must not report a clean skip
run env WEAVE_UNINSTALL_ALL_CHILD=1 PATH="$no_hermes_bin" bash "$uninstaller" --hermes >/dev/null 2>&1 && status=0 || status=$?
if [ "$status" = "0" ] || [ "$status" = "3" ]; then
  fail "a bare uninstall without hermes exited $status while router config was still present"
fi

# --- uninstall restores the parked model ---
run env FAKE_HERMES_FAIL="get model.provider" bash "$uninstaller" --hermes >/dev/null 2>&1 \
  && fail "uninstall discarded state when it could not read model.provider"
[ -f "$parked" ] || fail "uninstall discarded the saved model on a read failure"
run bash "$uninstaller" --hermes >/dev/null 2>&1 || fail "uninstall failed"
[ "$(get "$cfg" .model.provider)" = "nvidia" ] || fail "uninstall did not restore model.provider: $(cat "$cfg")"
[ "$(get "$cfg" .model.default)" = "z-ai/glm-5.3-flash" ] || fail "uninstall did not restore model.default"
[ "$(get "$cfg" '.providers.weave // empty')" = "" ] || fail "uninstall left providers.weave"
[ "$(get "$cfg" .providers.mine.api)" = "https://example.invalid/v1" ] || fail "uninstall removed another provider"
grep -q '^WEAVE_ROUTER_API_KEY=' "$env_file" && fail "uninstall left the router key"
grep -qx 'NVIDIA_API_KEY=nv-keep' "$env_file" || fail "uninstall removed other .env lines"
[ ! -e "$parked" ] || fail "uninstall left the parked file"
[ "$(get "$hh/profiles/wizard/config.yaml" .model.provider)" = "custom:weave" ] || fail "uninstall without --profile touched another profile"

run bash "$uninstaller" --hermes --profile wizard >/dev/null 2>&1 || fail "--profile uninstall failed"
profile_cfg="$hh/profiles/wizard/config.yaml"
profile_env="$hh/profiles/wizard/.env"
[ "$(get "$profile_cfg" .model.provider)" = "nvidia" ] || fail "--profile uninstall did not restore the profile"
[ "$(get "$profile_cfg" .model.default)" = "z-ai/glm-5.3-flash" ] || fail "--profile uninstall did not restore the profile's model"
[ "$(get "$profile_cfg" '.providers.weave // empty')" = "" ] || fail "--profile uninstall left the profile's weave provider"
grep -q '^WEAVE_ROUTER_API_KEY=' "$profile_env" && fail "--profile uninstall left the profile's router key"
grep -qx 'NVIDIA_API_KEY=nv-keep' "$profile_env" || fail "--profile uninstall removed other profile .env lines"
[ ! -e "$hh/profiles/wizard/.weave-router-parked" ] || fail "--profile uninstall left the profile's parked file"

# --- bare --uninstall: hermes reports only when it was configured ---
run env WEAVE_UNINSTALL_ALL_CHILD=1 bash "$uninstaller" --hermes >/dev/null 2>&1 && status=0 || status=$?
[ "$status" = "3" ] || fail "uninstall-all child for an unconfigured Hermes exited $status, want 3"
install_with_key rk_hermes_three >/dev/null 2>&1 || fail "install before uninstall-all failed"
output="$(run bash "$uninstaller" 2>&1)" || fail "uninstall-all failed: $output"
printf '%s' "$output" | grep -q 'Removed Weave Router from: .*Hermes Agent' || fail "uninstall-all did not report Hermes: $output"
[ "$(get "$cfg" .model.provider)" = "nvidia" ] || fail "uninstall-all did not restore the model"
[ "$(get "$cfg" .model.default)" = "z-ai/glm-5.3-flash" ] || fail "uninstall-all did not restore the model default"
[ "$(get "$cfg" '.providers.weave // empty')" = "" ] || fail "uninstall-all left providers.weave"
grep -q '^WEAVE_ROUTER_API_KEY=' "$env_file" && fail "uninstall-all left the router key"
[ ! -e "$parked" ] || fail "uninstall-all left the parked file"

# --- a provider picked after the install is not overwritten ---
seed_profile "$hh/profiles/aftermath"
install_with_key rk_after --profile aftermath >/dev/null 2>&1 || fail "install for the aftermath profile failed"
jq '.model.provider = "anthropic" | .model.default = "claude-sonnet-4"' "$hh/profiles/aftermath/config.yaml" >"$work/a.json"
mv "$work/a.json" "$hh/profiles/aftermath/config.yaml"
run bash "$uninstaller" --hermes --profile aftermath >/dev/null 2>&1 || fail "uninstall after a model change failed"
[ "$(get "$hh/profiles/aftermath/config.yaml" .model.provider)" = "anthropic" ] || fail "uninstall overwrote a provider chosen after the install"
[ "$(get "$hh/profiles/aftermath/config.yaml" .model.default)" = "claude-sonnet-4" ] || fail "uninstall overwrote a model chosen after the install"
[ "$(get "$hh/profiles/aftermath/config.yaml" '.providers.weave // empty')" = "" ] || fail "uninstall left the weave provider after a model change"
grep -q '^WEAVE_ROUTER_API_KEY=' "$hh/profiles/aftermath/.env" && fail "uninstall left the router key after a model change"
[ ! -e "$hh/profiles/aftermath/.weave-router-parked" ] || fail "uninstall left the parked file after a model change"

# --- a hand-written weave provider is left alone ---
seed_profile "$hh/profiles/handwritten"
jq '.providers.weave = {"api":"https://own.invalid/v1"} | .model = {"provider":"custom:weave","default":"mine"}' "$hh/profiles/handwritten/config.yaml" >"$work/hw.json"
mv "$work/hw.json" "$hh/profiles/handwritten/config.yaml"
run bash "$uninstaller" --hermes --profile handwritten >"$work/hw.out" 2>&1 || fail "uninstall over a hand-written provider failed"
grep -q "wasn't written by the installer" "$work/hw.out" || fail "no ownership warning: $(cat "$work/hw.out")"
[ "$(get "$hh/profiles/handwritten/config.yaml" .providers.weave.api)" = "https://own.invalid/v1" ] || fail "uninstall deleted a hand-written provider"
[ "$(get "$hh/profiles/handwritten/config.yaml" .model.provider)" = "custom:weave" ] || fail "uninstall changed a hand-written profile's provider"
[ "$(get "$hh/profiles/handwritten/config.yaml" .model.default)" = "mine" ] || fail "uninstall changed a hand-written profile's model"
run env WEAVE_UNINSTALL_ALL_CHILD=1 bash "$uninstaller" --hermes --profile handwritten >/dev/null 2>&1 && status=0 || status=$?
[ "$status" = "3" ] || fail "a bare uninstall treated a hand-written provider as its own (exit $status)"

# --- a hand-written provider using the README's key name is still left alone ---
# The top-level README suggests WEAVE_ROUTER_API_KEY, so a hand-wired profile
# may hold that line; it is not proof the installer wrote the provider.
hk="$hh/profiles/handkey"
seed_profile "$hk"
jq '.providers.weave = {"api":"https://own.invalid/v1","key_env":"WEAVE_ROUTER_API_KEY"} | .model = {"provider":"custom:weave","default":"mine"}' "$hk/config.yaml" >"$work/hk.json"
mv "$work/hk.json" "$hk/config.yaml"
printf 'WEAVE_ROUTER_API_KEY=rk_mine\n' >>"$hk/.env"
toggle off --profile handkey || fail "off over a hand-written provider failed"
[ "$(get "$hk/config.yaml" .model.provider)" = "custom:weave" ] || fail "off toggled a hand-written provider"
[ ! -e "$hk/.weave-router-parked" ] || fail "off parked a hand-written profile's model"
run env WEAVE_UNINSTALL_ALL_CHILD=1 bash "$uninstaller" --hermes --profile handkey >/dev/null 2>&1 && status=0 || status=$?
[ "$status" = "3" ] || fail "a bare uninstall claimed a hand-written provider with a key line (exit $status)"
run bash "$uninstaller" --hermes --profile handkey >/dev/null 2>&1 || fail "uninstall over a hand-written keyed provider failed"
[ "$(get "$hk/config.yaml" .providers.weave.api)" = "https://own.invalid/v1" ] || fail "uninstall deleted a hand-written keyed provider"
[ "$(get "$hk/config.yaml" .model.default)" = "mine" ] || fail "uninstall changed a hand-written keyed profile's model"
grep -qx 'WEAVE_ROUTER_API_KEY=rk_mine' "$hk/.env" || fail "uninstall removed a hand-written key line"

# --- an install claims the provider; re-runs over it stay quiet; uninstall releases it ---
install_with_key rk_claim --profile handkey >"$work/claim.out" 2>&1 || fail "install over the hand-written keyed provider failed"
grep -q 'Replacing the existing providers.weave' "$work/claim.out" || fail "no warning before replacing a keyed provider"
[ -f "$hk/.weave-router-owned" ] || fail "install did not leave its ownership marker"
install_with_key rk_claim --profile handkey >"$work/claim2.out" 2>&1 || fail "re-install over the claimed provider failed"
grep -q 'Replacing the existing' "$work/claim2.out" && fail "re-install warned about its own provider when no model was parked"
run bash "$uninstaller" --hermes --profile handkey >/dev/null 2>&1 || fail "uninstall of the claimed provider failed"
[ "$(get "$hk/config.yaml" '.providers.weave // empty')" = "" ] || fail "uninstall left the provider it wrote"
[ ! -e "$hk/.weave-router-owned" ] || fail "uninstall left the ownership marker"
grep -q '^WEAVE_ROUTER_API_KEY=' "$hk/.env" && fail "uninstall left the router key it wrote"
rm -rf "$hk"

# --- --profile only ever means one Hermes profile ---
run bash "$uninstaller" --codex --profile wizard >/dev/null 2>&1 && fail "--profile was accepted with --codex"
run bash "$uninstaller" --profile '' --hermes >/dev/null 2>&1 && fail "an empty --profile name was accepted"
run bash "$installer" --hermes --profile '' --non-interactive >/dev/null 2>&1 && fail "an empty --profile name was accepted by the installer"
install_with_key rk_only --profile wizard >/dev/null 2>&1 || fail "wizard reinstall failed"
install_with_key rk_default >/dev/null 2>&1 || fail "default reinstall failed"
run bash "$uninstaller" --profile wizard >/dev/null 2>&1 || fail "a bare --uninstall --profile failed"
[ "$(get "$hh/profiles/wizard/config.yaml" '.providers.weave // empty')" = "" ] || fail "a bare --uninstall --profile skipped its profile"
[ "$(get "$cfg" .model.provider)" = "custom:weave" ] || fail "a bare --uninstall --profile uninstalled another profile too"
run bash "$uninstaller" --hermes --profile wizard >/dev/null 2>&1 || fail "second --profile uninstall failed"
run bash "$uninstaller" --hermes >/dev/null 2>&1 || fail "uninstall of the default profile failed"

# --- a failed model read never parks an empty model ---
for field in model.provider model.default; do
  seed_profile "$hh/profiles/parkfail"
  rm -f "$hh/profiles/parkfail/.weave-router-parked"
  if run env FAKE_HERMES_FAIL="get $field" WEAVE_ROUTER_KEY=rk_park bash "$installer" --hermes --profile parkfail \
    --quiet --non-interactive --base-url http://127.0.0.1:9 --email dev@example.com >/dev/null 2>&1; then
    fail "install reported success after reading $field failed"
  fi
  [ ! -f "$hh/profiles/parkfail/.weave-router-parked" ] || fail "a failed $field read still parked a model"
  [ "$(get "$hh/profiles/parkfail/config.yaml" .model.provider)" = "nvidia" ] || fail "a failed $field read still switched the provider"
done
rm -rf "$hh/profiles/parkfail"

# --- setup stays Claude Code + Codex only, without breaking its own flags ---
setup_out="$work/setup.out"
status=0
run bash "$installer" setup --hermes --non-interactive >"$setup_out" 2>&1 || status=$?
[ "$status" = "2" ] || fail "setup --hermes was not refused (exit $status)"
grep -q "setup configures Claude Code and Codex CLI only" "$setup_out" || fail "setup --hermes refused without saying why: $(cat "$setup_out")"
status=0
run bash "$installer" setup --profile wizard --non-interactive >"$setup_out" 2>&1 || status=$?
[ "$status" = "2" ] || fail "setup --profile was not refused (exit $status)"
# No key is available here, so each client run stops at its key check (exit
# 1). What matters is that it got that far: past the parser and the guard
# (exit 2), and into its own client's install path.
for client in --claude --codex; do
  status=0
  run bash "$installer" setup "$client" --non-interactive --base-url http://127.0.0.1:9 \
    --email dev@example.com --dir "$work/setup-dir$client" >"$setup_out" 2>&1 || status=$?
  [ "$status" != "2" ] || fail "setup $client was refused as a usage error: $(cat "$setup_out")"
  grep -q "target=${client#--} " "$setup_out" || fail "setup $client never reached the ${client#--} install: $(cat "$setup_out")"
  if grep -q "setup configures Claude Code and Codex CLI only" "$setup_out"; then
    fail "setup $client was refused by the Hermes guard"
  fi
done

echo "PASS: hermes install lifecycle"
