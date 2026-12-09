#!/usr/bin/env bash
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
installer="$script_dir/../install.sh"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
fake_bin="$work/bin"
mkdir -p "$fake_bin"
printf '%s\n' '#!/usr/bin/env bash' 'printf "0.0.0\n"' >"$fake_bin/pi"
chmod +x "$fake_bin/pi"

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

source "$script_dir/secret_permissions.bash"

for scope in user project dir; do
  secret_fixture "pi-$scope" "$scope"
  pi_dir="$config_base/.pi"
  [ "$scope" != user ] || pi_dir="$pi_dir/agent"
  models="$pi_dir/models.json"
  key_file="$pi_dir/.weave_router_key"

  secret_install --pi || fail "fresh pi install ($scope)"
  assert_secret_mode "$models"
  assert_secret_mode "$key_file"
  grep -Fq "$secret_key" "$models" || fail "missing pi model key ($scope)"
  [ "$(cat "$key_file")" = "$secret_key" ] || fail "missing pi key ($scope)"
  assert_no_secret_temps "$pi_dir" "$models" "$key_file"

  printf '{}\n' >"$models"
  printf 'previous key\n' >"$key_file"
  for target in "$models" "$key_file"; do
    chmod 644 "$models" "$key_file"
    assert_chmod_failure "$target" --pi
    assert_no_secret_temps "$pi_dir"
  done
  secret_install update --pi || fail "pi update ($scope)"
  assert_secret_mode "$models"
  assert_secret_mode "$key_file"
  grep -Fq "$secret_key" "$models" || fail "missing pi model update key ($scope)"
  [ "$(cat "$key_file")" = "$secret_key" ] || fail "missing pi update key ($scope)"
  assert_no_secret_temps "$pi_dir" "$models" "$key_file"
done

echo "pi installer secret permission tests passed"
