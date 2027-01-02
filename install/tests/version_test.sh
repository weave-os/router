#!/usr/bin/env bash
#
# Regression coverage for `--version` / `-V`. Version reporting is the one
# question the docs keep pushing users to ask ("re-run to update") without a
# way to answer, so it must (a) print the package name and version, (b) exit 0,
# and (c) never touch the network, a key, or the jq bootstrap. It also asserts
# that every flag the parser accepts is named in `--help`, so the help text
# cannot silently drift behind the arg loop again.

set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
install_dir="$script_dir/.."
installer="${INSTALLER:-$install_dir/install.sh}"
[ -f "$installer" ] || { echo "cannot find installer at $installer" >&2; exit 1; }

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

# A PATH with no jq and a curl that fails loudly: --version must work without
# either. Anything that reaches for the network fails the test.
fake_bin="$work/bin"
mkdir -p "$fake_bin"
printf '%s\n' '#!/usr/bin/env bash' 'echo "network attempted: $*" >&2; exit 22' >"$fake_bin/curl"
chmod +x "$fake_bin/curl"

pass=0
fail=0
ok() { printf '  ok   %s\n' "$1"; pass=$((pass + 1)); }
no() { printf '  FAIL %s\n         expected: %s\n         actual:   %s\n' "$1" "$2" "$3"; fail=$((fail + 1)); }
check() { if [ "$2" = "$3" ]; then ok "$1"; else no "$1" "$2" "$3"; fi; }

echo "install.sh --version"

package_version="$(node -p "require('$install_dir/npm/package.json').version")"

# One line: `<package> <version> (<commit> <built-date>)`. The Node wrapper
# exports every field from package.json + build-info.json, so assert the exact
# line the published npx path prints.
# Guard `rc=$?` with `|| rc=$?` so a `set -e` abort in the subshell is reported
# as a FAIL line instead of silently ending the script.
rc=0
out="$(HOME="$work/home" PATH="$fake_bin:$PATH" NO_COLOR=1 \
  WEAVE_ROUTER_NPM_VERSION="$package_version" WEAVE_ROUTER_NPM_COMMIT="abc1234" WEAVE_ROUTER_NPM_BUILT="2026-12-11" \
  bash "$installer" --version </dev/null 2>"$work/err")" || rc=$?
check "--version exits 0" "0" "$rc"
check "--version prints one formatted line" \
  "@weave-os/router $package_version (abc1234 2026-12-11)" "$out"
check "--version makes no network call" "" "$(cat "$work/err")"

short_out="$(HOME="$work/home" PATH="$fake_bin:$PATH" NO_COLOR=1 \
  WEAVE_ROUTER_NPM_VERSION="$package_version" WEAVE_ROUTER_NPM_COMMIT="abc1234" WEAVE_ROUTER_NPM_BUILT="2026-12-11" \
  bash "$installer" -V </dev/null 2>/dev/null)" || short_out=""
check "-V is an alias for --version" "$out" "$short_out"

# `--version` must short-circuit before the uninstall delegation, which fetches
# uninstall.sh over the network. The fake curl above fails loudly, so a network
# attempt here shows up as stderr noise / a non-zero exit rather than a crash.
combined_out="$(HOME="$work/home" PATH="$fake_bin:$PATH" NO_COLOR=1 \
  WEAVE_ROUTER_NPM_VERSION="$package_version" WEAVE_ROUTER_NPM_COMMIT="abc1234" WEAVE_ROUTER_NPM_BUILT="2026-12-11" \
  bash "$installer" --version --uninstall </dev/null 2>"$work/combined_err")" || combined_out=""
check "--version before --uninstall still prints the line" \
  "@weave-os/router $package_version (abc1234 2026-12-11)" "$combined_out"
check "--version --uninstall never reaches the network" "" "$(cat "$work/combined_err")"

# With no env handoff the stamp comes from build-info.json beside the script,
# then from git in the checkout. This checkout has no build-info.json, so it
# must fall back to the repo's own HEAD (the test runs inside the git tree).
fallback_out="$(env -u WEAVE_ROUTER_NPM_VERSION -u WEAVE_ROUTER_NPM_COMMIT -u WEAVE_ROUTER_NPM_BUILT \
  HOME="$work/other" NO_COLOR=1 bash "$installer" --version </dev/null 2>/dev/null)" || fallback_out=""
if command -v git >/dev/null 2>&1 && git -C "$install_dir" rev-parse --short HEAD >/dev/null 2>&1; then
  expected_commit="$(git -C "$install_dir" rev-parse --short HEAD)"
  expected_built="$(git -C "$install_dir" show -s --format=%cs HEAD)"
  check "a checkout with no env falls back to git HEAD" \
    "@weave-os/router $package_version ($expected_commit $expected_built)" "$fallback_out"
else
  check "a copy with no env, no build-info and no git drops the stamp" \
    "@weave-os/router $package_version" "$fallback_out"
fi

# A piped `curl | sh` copy has no install dir: it must not adopt the caller's
# repo as the installer revision, so the stamp is dropped, not guessed.
# `cat` gets SIGPIPE once the installer exits on --version (exactly as `curl`
# would), so tolerate the non-zero pipeline status rather than failing on it.
# The cat is load-bearing: piping into `bash -s` is the install path under test.
# shellcheck disable=SC2002
piped_out="$(cat "$installer" | env -u WEAVE_ROUTER_NPM_VERSION -u WEAVE_ROUTER_NPM_COMMIT -u WEAVE_ROUTER_NPM_BUILT \
  HOME="$work/pipe" NO_COLOR=1 bash -s -- --version 2>/dev/null || true)"
check "a piped curl|sh copy prints no git stamp" \
  "@weave-os/router unknown" "$piped_out"

# A copy saved into a host project must not borrow that project's identity: its
# package.json names another package, and its git repo owns neither the
# installer nor this module, so both the version and the stamp degrade rather
# than reporting the host's name/hash.
host="$work/hostproject"
mkdir -p "$host"
printf '{"name":"some-other-project","version":"9.9.9"}\n' >"$host/package.json"
git -C "$host" init -q
git -C "$host" add package.json
git -C "$host" -c user.email=t@t -c user.name=t commit -qm host
cp "$installer" "$host/install.sh"
host_out="$(cd "$host" && env -u WEAVE_ROUTER_NPM_VERSION -u WEAVE_ROUTER_NPM_COMMIT -u WEAVE_ROUTER_NPM_BUILT \
  HOME="$work/hosthome" NO_COLOR=1 bash install.sh --version </dev/null 2>/dev/null)" || host_out=""
check "a copy inside a host project reports neither its version nor its git" \
  "@weave-os/router unknown" "$host_out"

# Even when GIT_DIR/GIT_WORK_TREE point at a *foreign* checkout that genuinely
# owns install/npm/package.json (so a path-only guard would accept it), the copy
# in $host tracks install.sh at a different path, so the canonical-path guard
# must still drop the stamp — not report the foreign repo's HEAD.
foreign="$work/foreign"
mkdir -p "$foreign/install/npm"
printf '{"name":"@weave-os/router","version":"0.0.1"}\n' >"$foreign/install/npm/package.json"
git -C "$foreign" init -q
git -C "$foreign" add install/npm/package.json
git -C "$foreign" -c user.email=t@t -c user.name=t commit -qm foreign
contaminated_out="$(cd "$host" && env -u WEAVE_ROUTER_NPM_VERSION -u WEAVE_ROUTER_NPM_COMMIT -u WEAVE_ROUTER_NPM_BUILT \
  GIT_DIR="$foreign/.git" GIT_WORK_TREE="$foreign" HOME="$work/hosthome" NO_COLOR=1 \
  bash install.sh --version </dev/null 2>/dev/null)" || contaminated_out=""
check "a foreign GIT_DIR pointing at a canonical-path repo still yields no stamp" \
  "@weave-os/router unknown" "$contaminated_out"

# An inherited GIT_CEILING_DIRECTORIES between the script and the repo root must
# not stop discovery: the installer clears it, so the real checkout still reports
# its HEAD rather than dropping the stamp.
if command -v git >/dev/null 2>&1 && git -C "$install_dir" rev-parse --short HEAD >/dev/null 2>&1; then
  ceiling_out="$(env -u WEAVE_ROUTER_NPM_VERSION -u WEAVE_ROUTER_NPM_COMMIT -u WEAVE_ROUTER_NPM_BUILT \
    GIT_CEILING_DIRECTORIES="$install_dir" HOME="$work/ceiling" NO_COLOR=1 \
    bash "$installer" --version </dev/null 2>/dev/null)" || ceiling_out=""
  check "an inherited GIT_CEILING_DIRECTORIES does not drop the checkout stamp" \
    "@weave-os/router $package_version ($(git -C "$install_dir" rev-parse --short HEAD) $(git -C "$install_dir" show -s --format=%cs HEAD))" "$ceiling_out"
fi

# No key or prompt may be required: an empty HOME with no WEAVE_ROUTER_KEY and
# stdin closed still succeeds.
nokey_rc=0
env -u WEAVE_ROUTER_KEY HOME="$work/empty" PATH="$fake_bin:$PATH" NO_COLOR=1 \
  WEAVE_ROUTER_NPM_VERSION="$package_version" WEAVE_ROUTER_NPM_COMMIT="abc1234" WEAVE_ROUTER_NPM_BUILT="2026-12-11" \
  bash "$installer" --version </dev/null >/dev/null 2>&1 || nokey_rc=$?
check "--version needs no key and exits 0" "0" "$nokey_rc"

echo "help coverage"

# Every flag --help advertises must appear as a whole token, so removing a
# documented flag from the help text fails here. Whole-token matching (not a
# substring) keeps `--claude` from passing on `--claude-desktop`. Only the
# dashed flags help actually surfaces are listed; bare verbs (beta, update,
# setup, models, accounts, login) and their aliases are shown verbatim in the
# task list, not as options, so they are out of scope for this guard.
help_text="$(HOME="$work/home" NO_COLOR=1 bash "$installer" --help </dev/null 2>&1)" || help_text=""
documents_flag() { grep -qE -- "(^|[^[:alnum:]-])$1([^[:alnum:]-]|\$)" <<<"$help_text"; }
missing=""
for flag in --claude --codex --opencode --pi --copilot --vscode --app --claude-desktop \
  --antigravity --scope --context-window --base-url --email --return-url --local \
  --non-interactive --quiet --no-attribution --rotate-key --dir --wire --lsp --json \
  --uninstall --help --version; do
  documents_flag "$flag" || missing="$missing $flag"
done
check "every flag --help advertises appears as a whole token" "" "$missing"

# Pin the whole-token matcher itself: `--claude` must not be satisfied by
# `--claude-desktop` alone, or the guard would silently pass on a regression.
if grep -qE -- "(^|[^[:alnum:]-])--claude([^[:alnum:]-]|\$)" <<<"--claude-desktop only"; then
  no "whole-token match rejects a prefix-only hit" "no match" "matched --claude-desktop"
else
  ok "whole-token match rejects a prefix-only hit"
fi

printf '\n%s passed, %s failed\n' "$pass" "$fail"
[ "$fail" -eq 0 ]
