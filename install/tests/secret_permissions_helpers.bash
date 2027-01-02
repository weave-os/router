secret_key=rk_offline_secret_permissions

secret_fixture() {
  secret_root="${work:?}/secret-$1"
  secret_home="$secret_root/home"
  secret_project="$secret_root/project"
  secret_bin="$secret_root/bin"
  secret_log="$secret_root/chmod.log"
  secret_mktemp_log="$secret_root/mktemp.log"
  mkdir -p "$secret_home" "$secret_project" "$secret_bin" "$secret_root/tmp"
  secret_real_chmod="$(command -v chmod)"
  secret_real_mktemp="$(command -v mktemp)"
  cat >"$secret_bin/curl" <<'STUB'
#!/usr/bin/env bash
[ "${!#}" = "http://127.0.0.1:9/validate" ] || exit 22
while [ $# -gt 0 ]; do
  case "$1" in
    -o) printf '%s' '{}' >"$2"; shift 2 ;;
    -w) printf '200'; shift 2 ;;
    *) shift ;;
  esac
done
STUB
  cat >"$secret_bin/chmod" <<'STUB'
#!/usr/bin/env bash
printf '%s\n' "$*" >>"$SECRET_CHMOD_LOG"
if [ "$#" -eq 2 ] && [ "$1" = 600 ]; then
  if [ "$2" = "$SECRET_FAIL_CHMOD" ]; then exit 1; fi
  if [ -n "$SECRET_FAIL_TEMP_CHMOD" ] && [[ "$2" == "$SECRET_FAIL_TEMP_CHMOD".weave-tmp.* ]]; then
    [ ! -s "$2" ] || exit 2
    printf 'blocked temp chmod: %s\n' "$2" >>"$SECRET_CHMOD_LOG"
    exit 1
  fi
  if grep -Fq -- "$WEAVE_ROUTER_KEY" "$2"; then
    printf 'key already written: %s\n' "$2" >>"$SECRET_CHMOD_LOG"
  fi
fi
exec "$SECRET_REAL_CHMOD" "$@"
STUB
  cat >"$secret_bin/mktemp" <<'STUB'
#!/usr/bin/env bash
case "${!#}" in
  *.weave-tmp.*) printf '%s %s\n' "$(umask)" "${!#}" >>"$SECRET_MKTEMP_LOG" ;;
esac
exec "$SECRET_REAL_MKTEMP" "$@"
STUB
  cat >"$secret_bin/mv" <<'STUB'
#!/usr/bin/env bash
if [ -n "$SECRET_FAIL_MOVE" ] && [ "${!#}" = "$SECRET_FAIL_MOVE" ]; then
  if [ "$#" -eq 3 ] && [ "$1" = -f ] && grep -Fq -- "$WEAVE_ROUTER_KEY" "$2"; then
    printf 'blocked rename: %s\n' "$SECRET_FAIL_MOVE" >>"$SECRET_CHMOD_LOG"
  fi
  exit 1
fi
exec "$SECRET_REAL_MV" "$@"
STUB
  secret_real_mv="$(command -v mv)"
  printf '%s\n' '#!/usr/bin/env bash' 'exit 0' >"$secret_bin/pi"
  chmod +x "$secret_bin/curl" "$secret_bin/chmod" "$secret_bin/mktemp" "$secret_bin/mv" "$secret_bin/pi"
  # shellcheck disable=SC2034
  case "$1" in
    user|setup|symlink) secret_args=(--scope user); secret_base="$secret_home" ;;
    project)
      git -C "$secret_project" init -q
      secret_args=(--scope project); secret_base="$secret_project" ;;
    dir) secret_args=(--dir "$secret_root/custom"); secret_base="$secret_root/custom" ;;
  esac
}

secret_run() (
  umask 022
  cd "$secret_project" || exit
  HOME="$secret_home" XDG_CACHE_HOME="$secret_home/.cache" TMPDIR="$secret_root/tmp" \
    PATH="$secret_bin:$PATH" WEAVE_ROUTER_KEY="$secret_key" NO_COLOR=1 \
    WEAVE_CODEX_STATUS_UPDATE=0 SECRET_REAL_CHMOD="$secret_real_chmod" \
    SECRET_CHMOD_LOG="$secret_log" SECRET_FAIL_CHMOD="${secret_fail_chmod:-}" \
    SECRET_FAIL_TEMP_CHMOD="${secret_fail_temp_chmod:-}" \
    SECRET_REAL_MKTEMP="$secret_real_mktemp" SECRET_MKTEMP_LOG="$secret_mktemp_log" \
    SECRET_REAL_MV="$secret_real_mv" SECRET_FAIL_MOVE="${secret_fail_move:-}" \
    bash "${installer:?}" "$@" "${secret_args[@]}" --quiet --non-interactive \
      --base-url http://127.0.0.1:9 </dev/null >"$secret_root/out" 2>"$secret_root/err"
)

secret_assert_private_staging() {
  local mask template
  [ -s "$secret_mktemp_log" ] || fail "did not create staging for $1"
  while read -r mask template; do
    [ "$template" = "$1.weave-tmp.XXXXXX" ] || fail "unexpected staging location: $template"
    [ "$mask" = 0077 ] || fail "created staging for $1 with umask $mask, expected 0077"
  done <"$secret_mktemp_log"
}

secret_assert_private() {
  local mode
  case "$(uname -s)" in
    Darwin) mode="$(stat -f '%Lp' "$1")" ;;
    *) mode="$(stat -c '%a' "$1")" ;;
  esac
  [ "$mode" = 600 ] || fail "$1 has mode $mode, expected 600"
  grep -Fq -- "$secret_key" "$1" || fail "$1 does not contain the test key"
}

secret_assert_no_copies() {
  local directory="$1" allowed file
  shift
  for file in "$directory"/* "$directory"/.[!.]* "$directory"/..?* "$secret_root/tmp"/*; do
    [ -f "$file" ] || continue
    for allowed in "$@"; do
      [ "$file" != "$allowed" ] || continue 2
    done
    case "$file" in
      *.weave-tmp.*|*/weave-codex.*|*/weave-codex-*.??????|*/weave-setup.*)
        fail "temporary file left behind: $file" ;;
    esac
    if grep -Fq -- "$secret_key" "$file"; then fail "unexpected key in $file"; fi
  done
}

secret_expect_chmod_failure() {
  local target="$1" status=0
  shift
  cp "$target" "$secret_root/original"
  : >"$secret_log"
  secret_fail_chmod="$target" secret_run "$@" || status=$?
  grep -Fxq "600 $target" "$secret_log" || fail "did not try chmod 600 on $target"
  [ "$status" = 4 ] || fail "expected secret write status 4 for $target; got $status"
  grep -Fq -- "$target" "$secret_root/err" || fail "error did not name $target"
  cmp -s "$target" "$secret_root/original" || fail "changed $target despite chmod failure"
}

secret_assert_chmod_before_key() {
  grep -Fxq "600 $1" "$secret_log" || fail "did not secure existing $1"
  if grep -Fxq "key already written: $1" "$secret_log"; then
    fail "wrote the key before chmod on $1"
  fi
}

secret_expect_symlink_rejected() {
  local target="$1" linked="$secret_root/linked-secret" status=0 mode
  shift
  rm -f "$target"
  printf 'linked target\n' >"$linked"
  chmod 644 "$linked"
  ln -s "$linked" "$target"
  : >"$secret_log"
  secret_run "$@" || status=$?
  [ "$status" -ne 0 ] || fail "accepted symlinked secret target $target"
  [ -L "$target" ] || fail "replaced symlinked secret target $target"
  [ "$(cat "$linked")" = "linked target" ] || fail "wrote through symlinked secret target $target"
  case "$(uname -s)" in
    Darwin) mode="$(stat -f '%Lp' "$linked")" ;;
    *) mode="$(stat -c '%a' "$linked")" ;;
  esac
  [ "$mode" = 644 ] || fail "changed the mode of symlink target for $target"
  if grep -Fxq "600 $target" "$secret_log"; then fail "chmodded symlinked secret target $target"; fi
  rm -f "$target" "$linked"
}

secret_expect_temp_failures() {
  local target="$1" status=0
  shift
  cp "$target" "$secret_root/original"
  : >"$secret_log"
  secret_fail_temp_chmod="$target" secret_run "$@" || status=$?
  grep -Fq "blocked temp chmod: $target.weave-tmp." "$secret_log" \
    || fail "did not chmod the empty temporary file for $target"
  [ "$status" = 4 ] || fail "expected status 4 after temp chmod failure for $target; got $status"
  grep -Fq -- "$target" "$secret_root/err" || fail "temp chmod error did not name $target"
  cmp -s "$target" "$secret_root/original" || fail "changed $target despite temp chmod failure"
  secret_assert_no_copies "${target%/*}"

  status=0
  : >"$secret_log"
  secret_fail_move="$target" secret_run "$@" || status=$?
  grep -Fxq "blocked rename: $target" "$secret_log" || fail "did not attempt to rename a key-bearing temp file for $target"
  [ "$status" = 4 ] || fail "expected status 4 after rename failure for $target; got $status"
  grep -Fq -- "$target" "$secret_root/err" || fail "rename error did not name $target"
  cmp -s "$target" "$secret_root/original" || fail "changed $target despite rename failure"
  secret_assert_no_copies "${target%/*}"
}
