#!/usr/bin/env bash
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
installer="${INSTALLER:-$script_dir/../install.sh}"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

fail() { echo "FAIL: $*" >&2; exit 1; }

# shellcheck source=install/tests/secret_permissions_helpers.bash
source "$script_dir/secret_permissions_helpers.bash"

for scope_case in user project dir; do
  secret_fixture "$scope_case"
  pi_dir="$secret_base/.pi"
  [ "$scope_case" != user ] || pi_dir="$pi_dir/agent"
  models="$pi_dir/models.json"
  key_file="$pi_dir/.weave_router_key"

  secret_run --pi || { cat "$secret_root/err" >&2; fail "fresh pi install ($scope_case)"; }
  secret_assert_private "$models"
  secret_assert_private_staging "$models"
  secret_assert_private "$key_file"
  if grep -Fxq "600 $key_file" "$secret_log"; then
    fail "fresh pi key file should be private without chmod ($scope_case)"
  fi
  secret_assert_no_copies "$pi_dir" "$models" "$key_file"

  printf '{}\n' >"$models"
  printf 'unrelated\n' >"$key_file"
  chmod 644 "$models" "$key_file"
  for target in "$models" "$key_file"; do
    secret_expect_chmod_failure "$target" --pi
    secret_assert_no_copies "$pi_dir"
    secret_expect_chmod_failure "$target" update --pi
    secret_assert_no_copies "$pi_dir"
  done
  secret_expect_temp_failures "$models" --pi
  chmod 644 "$models" "$key_file"
  : >"$secret_log"
  : >"$secret_mktemp_log"
  secret_run --pi || fail "pi reinstall ($scope_case)"
  secret_assert_chmod_before_key "$models"
  secret_assert_chmod_before_key "$key_file"
  secret_assert_private "$models"
  secret_assert_private_staging "$models"
  secret_assert_private "$key_file"
  secret_assert_no_copies "$pi_dir" "$models" "$key_file"
done

secret_fixture symlink
pi_dir="$secret_base/.pi/agent"
mkdir -p "$pi_dir"
secret_expect_symlink_rejected "$pi_dir/models.json" --pi
secret_expect_symlink_rejected "$pi_dir/.weave_router_key" --pi

echo "pi secret permissions regression tests passed"
