secret_key=rk_installer_permissions_fixture
real_chmod="$(command -v chmod)"
export real_chmod
chmod_log="$work/chmod.log"
export chmod_log

cat >"$fake_bin/chmod" <<'SH'
#!/usr/bin/env bash
printf '%s\n' "$*" >>"$chmod_log"
if [ "$#" -eq 2 ] && [ "$1" = 600 ] && [ "$2" = "${FAIL_CHMOD_PATH:-}" ]; then
  exit 1
fi
exec "$real_chmod" "$@"
SH
cat >"$fake_bin/curl" <<'SH'
#!/usr/bin/env bash
[ "${!#}" = 'http://127.0.0.1:9/validate' ] || exit 22
while [ "$#" -gt 0 ]; do
  case "$1" in
    -o) printf '{}' >"$2"; shift 2 ;;
    -w) printf '200'; shift 2 ;;
    *) shift ;;
  esac
done
SH
chmod +x "$fake_bin/chmod" "$fake_bin/curl"

secret_fixture() {
  local name="$1" scope="$2"
  fixture="$work/$name"
  mkdir -p "$fixture/home" "$fixture/project" "$fixture/dir" "$fixture/tmp"
  scope_args=(--scope "$scope")
  case "$scope" in
    user) config_base="$fixture/home" ;;
    project) git init -q "$fixture/project"; config_base="$fixture/project" ;;
    dir) scope_args=(--dir "$fixture/dir"); config_base="$fixture/dir" ;;
  esac
}

secret_install() (
  umask 022
  cd "$fixture/project"
  HOME="$fixture/home" XDG_CONFIG_HOME="$fixture/home/xdg" TMPDIR="$fixture/tmp" \
    CODEX_HOME= PI_CODING_AGENT_DIR= NO_COLOR=1 PATH="$fake_bin:$PATH" WEAVE_ROUTER_KEY="$secret_key" \
    bash "$installer" "${scope_args[@]}" --quiet --non-interactive \
      --base-url http://127.0.0.1:9 "$@"
)

assert_secret_mode() {
  local mode
  case "$(uname -s)" in
    Darwin) mode="$(stat -f '%Lp' "$1")" ;;
    *) mode="$(stat -c '%a' "$1")" ;;
  esac
  [ "$mode" = 600 ] || fail "$1 mode is $mode, expected 600"
}

assert_no_secret_temps() {
  local config_dir="$1"; shift
  local file
  [ -z "$(find "$config_dir" "$fixture/tmp" -name '.weave-secret.*' -print)" ] || fail "secret temp survived in $fixture"
  while IFS= read -r file; do
    case " $* " in
      *" $file "*) ;;
      *) fail "unexpected copy of router key in $file" ;;
    esac
  done < <(grep -rlF -- "$secret_key" "$config_dir" "$fixture/tmp" || true)
}

assert_chmod_failure() {
  local target="$1"; shift
  local status=0
  cp "$target" "$fixture/original"
  : >"$chmod_log"
  FAIL_CHMOD_PATH="$target" secret_install "$@" >"$fixture/stdout" 2>"$fixture/stderr" || status=$?
  grep -Fxq "600 $target" "$chmod_log" || fail "chmod stub did not see $target"
  [ "$status" -eq 4 ] || fail "expected secret write exit 4 for $target, got $status"
  grep -Fq "$target" "$fixture/stderr" || fail "stderr did not name $target"
  cmp -s "$fixture/original" "$target" || fail "changed $target after chmod failure"
}
