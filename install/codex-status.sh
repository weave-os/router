#!/usr/bin/env bash
# <!-- weave-router managed codex status -->
#
# Codex lifecycle hook for the Weave Router. Codex passes a JSON object on
# stdin; the Stop hook includes the last assistant message, which carries the
# router's routed-model marker when the selected model changes. The helper
# keeps the last known routed model per session and reflects it in the terminal
# title, so the active router remains visible between turns without injecting
# another message into the conversation.
#
# Savings come from the router, not from local arithmetic. Codex records its
# own requested model on every turn and never the served one, so the per-turn
# pricing the Claude Code statusline does cannot be reproduced here — it would
# price both sides of the comparison at the same model and report zero. The
# router already sums the real thing per session, so the hook fetches
# GET <base>/v1/sessions/<id>/cost and renders what it returns. The fetch runs
# in a detached subshell writing a cache the NEXT turn reads, so no turn ever
# blocks on the network, and every failure path leaves the title model-only.

set -euo pipefail
export PATH="$PATH:$HOME/.weave/bin"

# ---------- release signing key ----------
#
# PLACEHOLDER — release signing key is installed by the release pipeline.
# Verify-only RSA-2048 public key (SPKI PEM) for install/MANIFEST.sig.b64,
# the signature over install/MANIFEST. Fetched code is admitted only when
# MANIFEST verifies under this key and the body's SHA-256 matches its row.
# Nobody holds the private half of the placeholder, so until the pipeline
# stamps the real key every verification fails closed. See
# install/RELEASE_SIGNING.md.
IFS= read -r -d '' WEAVE_RELEASE_PUBKEY_PEM <<'WEAVE_RELEASE_PUBKEY_EOF' || true
-----BEGIN PUBLIC KEY-----
MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAqGz9B3LhWVSNpBZ1cck6
EGUcKmUuAickojEl+En+d2ZtcD3pl63A3Yk0CpfpsFd0TF1/ALseyfNfkYRXl6B1
CZJcbJ8+MTSM4XzCNp3ELLwPqDmVGd0xGnB4e6aTYi63DJrUC5q9gmn5lLQLM1NW
AWPzXlOH/+goGDRcycuqjZxdpAhdsPKbkzCquEmdsT2/ftbqskcmAOTMwWsKR5Tf
GH3LCbInZUgVi64Y5wqgMy3jlooPAVZXa5GqwOgV2fXwWT+UJRf4MKtx80DzWhGk
E56DB1TSwErC9jp6jTWqKgdcdgMBTykjN58gD/7AIDbUhcgdIx9+tF6yoezyjuoE
jQIDAQAB
-----END PUBLIC KEY-----
WEAVE_RELEASE_PUBKEY_EOF

# ---------- release manifest verification ----------
#
# Shared by every fetched-code path: a downloaded body may replace an
# installed file only after weave_verify_manifest accepts the fetched MANIFEST
# and weave_verify_file matches the body against that MANIFEST's row. These
# helpers are duplicated verbatim in cc-statusline.sh, codex-status.sh and
# install.sh (and the copies install.sh embeds); keep them identical.
#
# They add the first openssl call to the installed statusline and Codex hook;
# before this only install.sh needed openssl. Both return 0 when verified,
# 1 when verification fails, and WEAVE_VERIFY_UNAVAILABLE (2) when openssl or
# a SHA-256 tool is missing. Callers refuse the swap on any non-zero status,
# so a machine without openssl never auto-updates (fail closed);
# WEAVE_STATUSLINE_UPDATE=0 remains the way to turn the refresh off.
WEAVE_VERIFY_UNAVAILABLE=2

# weave_verify_manifest <manifest> <sig.b64> <pubkey-pem>
# Checks the base64 RSA/SHA-256 signature in <sig.b64> over <manifest> with
# `openssl dgst -sha256 -verify`, using the PEM text in <pubkey-pem>.
weave_verify_manifest() {
  local manifest="${1:-}" sig_b64="${2:-}" pubkey_pem="${3:-}" dir out rc=1
  command -v openssl >/dev/null 2>&1 || return "$WEAVE_VERIFY_UNAVAILABLE"
  [[ -f "$manifest" && -s "$manifest" && -f "$sig_b64" && -s "$sig_b64" ]] || return 1
  [[ "$pubkey_pem" == *"-----BEGIN PUBLIC KEY-----"* ]] || return 1
  dir="$(mktemp -d "${TMPDIR:-/tmp}/weave-verify.XXXXXX")" || return 1
  if printf '%s\n' "$pubkey_pem" >"$dir/pub.pem" \
     && tr -d ' \t\r\n' <"$sig_b64" >"$dir/sig.b64" \
     && [[ -s "$dir/sig.b64" ]] \
     && openssl base64 -d -A -in "$dir/sig.b64" -out "$dir/sig" 2>/dev/null \
     && [[ -s "$dir/sig" ]]; then
    if out="$(openssl dgst -sha256 -verify "$dir/pub.pem" -signature "$dir/sig" "$manifest" 2>/dev/null)" \
       && [[ "$out" == "Verified OK" ]]; then
      rc=0
    fi
  fi
  rm -rf "$dir"
  return "$rc"
}

# weave_sha256 <file>: print the lowercase hex SHA-256 of <file>.
weave_sha256() {
  local out
  if command -v sha256sum >/dev/null 2>&1; then
    out="$(sha256sum <"$1")" || return 1
  elif command -v shasum >/dev/null 2>&1; then
    out="$(shasum -a 256 <"$1")" || return 1
  else
    return "$WEAVE_VERIFY_UNAVAILABLE"
  fi
  printf '%s\n' "${out%% *}"
}

# weave_verify_file <manifest> <path-in-manifest> <candidate>
# Succeeds only when <manifest> has exactly one well-formed row for
# <path-in-manifest> (e.g. install/cc-statusline.sh) and its digest equals the
# SHA-256 of <candidate>. Call only after weave_verify_manifest accepted
# <manifest>.
weave_verify_file() {
  local manifest="${1:-}" path_in_manifest="${2:-}" candidate="${3:-}" rows got rc
  [[ -n "$path_in_manifest" && -f "$manifest" && -f "$candidate" ]] || return 1
  rows="$(awk -v n="$path_in_manifest" 'NF == 2 && $2 == n { print $1 }' "$manifest")" || return 1
  [[ "$rows" =~ ^[0-9a-f]{64}$ ]] || return 1
  got="$(weave_sha256 "$candidate")" && rc=0 || rc=$?
  [[ "$rc" -eq 0 ]] || return "$rc"
  [[ "$got" =~ ^[0-9a-f]{64}$ && "$got" == "$rows" ]]
}

# ---------- unsigned self-hoster opt-in ----------
#
# WEAVE_STATUSLINE_TRUST_UNSIGNED=1 lets a self-hoster fork that serves its own
# copies skip the signed-manifest check, so the fork does not need a signing
# pipeline of its own. It is honored only for a source URL the user overrode
# to a host other than raw.githubusercontent.com; the default publisher always
# verifies. It provides no security property: a tampered replacement can
# remove this gate along with everything else. These helpers are duplicated
# verbatim in cc-statusline.sh, codex-status.sh and install.sh (and the copies
# install.sh embeds); keep them identical.
WEAVE_TRUST_UNSIGNED_WARNING='WEAVE_STATUSLINE_TRUST_UNSIGNED=1: skipping signature verification. This is advisory only — a tampered replacement script can remove this gate. The real trust boundary is the signed manifest on the default publisher.'

# weave_trust_unsigned <url>: succeeds when WEAVE_STATUSLINE_TRUST_UNSIGNED=1
# and <url>'s host is set and is not the default publisher.
weave_trust_unsigned() {
  [ "${WEAVE_STATUSLINE_TRUST_UNSIGNED:-}" = "1" ] || return 1
  local host_pattern='^[A-Za-z][A-Za-z0-9+.-]*://([^/?#@]*@)?(\[[0-9A-Fa-f:.]+\]|[A-Za-z0-9.-]+)(:[0-9]*)?([/?#].*)?$'
  [[ "${1:-}" =~ $host_pattern ]] || return 1
  local host
  host="$(printf '%s' "${BASH_REMATCH[2]}" | tr '[:upper:]' '[:lower:]')"
  host="${host%.}"
  [ "$host" != "raw.githubusercontent.com" ]
}

# weave_warn_trust_unsigned <url>...: prints WEAVE_TRUST_UNSIGNED_WARNING to
# stderr once when any <url> is trusted unsigned.
weave_warn_trust_unsigned() {
  local url
  for url in "$@"; do
    if weave_trust_unsigned "$url"; then
      printf '%s\n' "$WEAVE_TRUST_UNSIGNED_WARNING" >&2
      return 0
    fi
  done
  return 0
}

# ---------- pinned release source ----------
#
# The self-refresh downloads only from an immutable release tag, never from a
# mutable branch. WEAVE_RELEASE_TAG is the release this copy belongs to and is
# stamped by the release pipeline. The copy on main carries the newest signed
# release's tag, so a refresh reads that line from main to learn which tag to
# fetch, refuses any tag that is not strictly newer than its own (no
# downgrades), and then downloads MANIFEST, MANIFEST.sig.b64 and the script
# from that tag. The tag only picks where to download from; the signature over
# MANIFEST is the trust boundary. See install/RELEASE_SIGNING.md.
WEAVE_RELEASE_TAG="router-v0.2.39"
WEAVE_RELEASE_REPO_URL="https://raw.githubusercontent.com/weave-os/router"

# weave_release_tag_newer <candidate> <floor>: succeeds when both are
# router-vX.Y.Z tags and <candidate> is strictly newer than <floor>.
weave_release_tag_newer() {
  local re='^router-v([0-9]{1,9})\.([0-9]{1,9})\.([0-9]{1,9})$' cand_parts floor_parts i
  [[ "${1:-}" =~ $re ]] || return 1
  cand_parts=("${BASH_REMATCH[@]:1}")
  [[ "${2:-}" =~ $re ]] || return 1
  floor_parts=("${BASH_REMATCH[@]:1}")
  for i in 0 1 2; do
    (( 10#${cand_parts[i]} > 10#${floor_parts[i]} )) && return 0
    (( 10#${cand_parts[i]} < 10#${floor_parts[i]} )) && return 1
  done
  return 1
}

# weave_release_advertised_tag <file>: print the WEAVE_RELEASE_TAG assignment
# found in a downloaded copy of this script, if it is a well-formed tag.
weave_release_advertised_tag() {
  local tag
  [ -f "${1:-}" ] || return 1
  tag="$(sed -n 's/^WEAVE_RELEASE_TAG="\(router-v[0-9.]*\)"$/\1/p' "$1" 2>/dev/null)" || return 1
  tag="${tag%%$'\n'*}"
  [[ "$tag" =~ ^router-v[0-9]{1,9}\.[0-9]{1,9}\.[0-9]{1,9}$ ]] || return 1
  printf '%s\n' "$tag"
}

# ---------- background self-refresh ----------
#
# Codex runs this helper on SessionStart and after every turn. Once per
# interval, use that lifecycle as the update check so installed helpers pick
# up router fixes without requiring the user to rerun the installer. The
# download is detached and swapped atomically; the current hook always
# finishes against the copy it started with.
#
# Downloads come from the newest signed release tag (see "pinned release
# source" above) and are swapped in only after the signed MANIFEST verifies.
#
# Set WEAVE_CODEX_STATUS_UPDATE=0 to disable it. Self-hosters can point
# WEAVE_CODEX_STATUS_URL at their own helper source; MANIFEST and
# MANIFEST.sig.b64 are then read from the same directory and must still verify
# under the embedded key, unless WEAVE_STATUSLINE_TRUST_UNSIGNED=1 and that URL
# is on another host (see "unsigned self-hoster opt-in" above), in which case
# only the shape checks apply. The common WEAVE_STATUSLINE_UPDATE and
# WEAVE_STATUSLINE_UPDATE_INTERVAL_DAYS variables remain accepted as aliases
# for users who configure both clients together.
#
# Fetched-code surface 3 (inventory in install.sh, "uninstall delegation"):
# the downloaded body replaces this hook and runs on the next Codex lifecycle
# event. It is swapped in only after weave_verify_manifest accepts the fetched
# MANIFEST and weave_verify_file matches the body to its row; on any failure
# the installed copy is left as it is.
weave_self_refresh() {
  # The published helper may predate classifier lifecycle forwarding. Do not
  # replace the hook implementation underneath an opted-in session.
  [ "${WEAVE_CAPTURE_LLM_CLASSIFIER:-}" = "1" ] && return 0
  [ "${WEAVE_CODEX_STATUS_UPDATE:-${WEAVE_STATUSLINE_UPDATE:-1}}" = "0" ] && return 0
  command -v curl >/dev/null 2>&1 || return 0

  local self="${BASH_SOURCE[0]:-$0}"
  [ -f "$self" ] && [ -w "$self" ] || return 0

  local interval_days="${WEAVE_CODEX_STATUS_UPDATE_INTERVAL_DAYS:-${WEAVE_STATUSLINE_UPDATE_INTERVAL_DAYS:-7}}"
  case "$interval_days" in
    ''|*[!0-9]*) return 0 ;;
  esac
  local interval_seconds=$(( interval_days * 86400 ))

  local cache_dir="${XDG_CACHE_HOME:-$HOME/.cache}/weave-router"
  mkdir -p "$cache_dir" 2>/dev/null || return 0
  local script_slug path_digest
  script_slug="$(printf '%s' "$self" | tr -c 'A-Za-z0-9._-' '_')"
  path_digest="$(printf '%s' "$self" | cksum | awk '{print $1}')"
  local stamp="$cache_dir/checked-at${script_slug}-${path_digest}-codex"

  local now stamp_mtime
  now="$(date +%s 2>/dev/null)" || return 0
  if [ -f "$stamp" ]; then
    stamp_mtime="$(stat -c %Y "$stamp" 2>/dev/null || stat -f %m "$stamp" 2>/dev/null)" || stamp_mtime=0
  else
    stamp_mtime=0
  fi
  if [ -n "${stamp_mtime:-}" ] && [ "$stamp_mtime" -gt 0 ] \
     && [ $(( now - stamp_mtime )) -lt "$interval_seconds" ]; then
    return 0
  fi

  # Stamp before forking so concurrent SessionStart/Stop hooks share one
  # download. A failed download consumes the interval; the next hook retries.
  : >"$stamp" 2>/dev/null || return 0

  local tmp="${self}.tmp.$$"
  (
    # Detach stdin so curl can't accidentally consume it, and silence all
    # output so nothing leaks into the client's display.
    exec </dev/null
    local base url outcome=fail unsigned=0 tag="" body_tag=""
    if [ -n "${WEAVE_CODEX_STATUS_URL:-}" ]; then
      url="$WEAVE_CODEX_STATUS_URL"
      base="${url%/*}"
      weave_trust_unsigned "$url" && unsigned=1
    else
      base=""
      if curl -fsSL --max-time 15 "$WEAVE_RELEASE_REPO_URL/main/install/codex-status.sh" -o "$tmp.channel" 2>/dev/null; then
        tag="$(weave_release_advertised_tag "$tmp.channel")" || tag=""
        if weave_release_tag_newer "$tag" "$WEAVE_RELEASE_TAG"; then
          base="$WEAVE_RELEASE_REPO_URL/$tag/install"
        else
          outcome=current
        fi
      fi
      rm -f "$tmp.channel"
      url="$base/codex-status.sh"
    fi
    # Verify before anything touches $self: the MANIFEST signature under the
    # embedded key, then this body's SHA-256 against its MANIFEST row. The
    # signature does not name a release, so the body's own WEAVE_RELEASE_TAG
    # must be newer than this copy's and, when fetched from a tag, equal it; an
    # older signed release replayed under a newer name or URL is refused. The shape checks stay as a second line of defence, and are
    # the only check for a source trusted unsigned. A body that downloaded but
    # failed a check is "rejected", not "fail": retrying it next turn would
    # fetch the same bytes again.
    if [ "$unsigned" = "1" ]; then
      curl -fsSL --max-time 15 "$url" -o "$tmp" 2>/dev/null && outcome=fetched
    elif [ -n "$base" ] \
       && curl -fsSL --max-time 15 "$base/MANIFEST" -o "$tmp.MANIFEST" 2>/dev/null \
       && curl -fsSL --max-time 15 "$base/MANIFEST.sig.b64" -o "$tmp.MANIFEST.sig.b64" 2>/dev/null \
       && curl -fsSL --max-time 15 "$url" -o "$tmp" 2>/dev/null; then
      outcome=rejected
      if weave_verify_manifest "$tmp.MANIFEST" "$tmp.MANIFEST.sig.b64" "$WEAVE_RELEASE_PUBKEY_PEM" \
         && weave_verify_file "$tmp.MANIFEST" "install/codex-status.sh" "$tmp" \
         && body_tag="$(weave_release_advertised_tag "$tmp")" \
         && weave_release_tag_newer "$body_tag" "$WEAVE_RELEASE_TAG" \
         && { [ -z "$tag" ] || [ "$body_tag" = "$tag" ]; }; then
        outcome=fetched
      fi
    fi
    if [ "$outcome" = "fetched" ]; then
      if [ -s "$tmp" ] \
         && head -n 1 "$tmp" | grep -q '^#!.*bash' \
         && [ "$(wc -c <"$tmp")" -ge 1024 ]; then
        outcome=verified
      else
        outcome=rejected
      fi
    fi
    rm -f "$tmp.MANIFEST" "$tmp.MANIFEST.sig.b64"
    if [ "$outcome" = "verified" ]; then
      if cmp -s "$tmp" "$self"; then
        rm -f "$tmp"
      else
        chmod 700 "$tmp" 2>/dev/null || true
        mv "$tmp" "$self" 2>/dev/null || rm -f "$tmp"
      fi
    else
      rm -f "$tmp"
    fi
  ) >/dev/null 2>&1 &
  disown 2>/dev/null || true
  return 0
}

async_title_enabled=0
[ ! -t 2 ] || async_title_enabled=1

state_root="${XDG_CACHE_HOME:-$HOME/.cache}/weave-router/codex"
helper_dir="$(cd "$(dirname "$0")" 2>/dev/null && pwd -P)"
disabled_marker="$helper_dir/.weave-router-disabled"
router_badge_sentinel=$'⁣⁠⁣⁠'

display_hidden_file() {
  printf '%s/display-hidden-%s' "$state_root" "$(printf '%s' "$helper_dir" | cksum | tr -c '0-9' '-')"
}

write_display_headers() {
  printf 'header = "X-Weave-Router-Key: %s"\n' "$2" >"$1"
  case "$3" in
    ''|*[!A-Za-z0-9@._+-]*) ;;
    *) printf 'header = "X-Weave-User-Email: %s"\n' "$3" >>"$1" ;;
  esac
}

refresh_display_settings() {
  local base_url="$1" header_file="$2" max_time="$3" display_url display_body hidden="0" hidden_file
  hidden_file="$(display_hidden_file)"
  display_url="${WEAVE_CODEX_DISPLAY_SETTINGS_URL:-}"
  if [ -z "$display_url" ]; then
    display_url="${base_url%/}"
    case "$display_url" in
      file://*) ;;
      *) display_url="${display_url%/v1}/v1/display-settings" ;;
    esac
  fi
  display_body="$(curl -fsS --max-time "$max_time" --max-filesize 8192 -K "$header_file" "$display_url" 2>/dev/null)" || return 0
  [ "$(jq -r '.hide_terminal_surfaces // false' <<<"$display_body" 2>/dev/null)" = "true" ] && hidden="1"
  printf '%s' "$hidden" >"$hidden_file.tmp.$$" 2>/dev/null && mv "$hidden_file.tmp.$$" "$hidden_file" 2>/dev/null
  rm -f "$hidden_file.tmp.$$" 2>/dev/null
  sync_weave_auto_model "$(jq -r 'if has("hide_weave_auto") then .hide_weave_auto | tostring else "" end' <<<"$display_body" 2>/dev/null)"
}

# Blind experiment subjects pick models freely and their arm decides what
# serves, so the router leaves Weave Auto out of their model list. A config
# still set to weave-auto falls back to Codex's default model instead, and a
# marker beside the config brings it back once the experiment ends, unless the
# user chose another model in between. A response without hide_weave_auto
# changes nothing.
sync_weave_auto_model() {
  local hide="$1" config marker tmp
  [ "$hide" = "true" ] || [ "$hide" = "false" ] || return 0
  config="$(codex_config_path)"
  [ -n "$config" ] && [ ! -L "$config" ] || return 0
  marker="$(dirname "$config")/.weave-auto-hidden"
  if [ "$hide" = "true" ]; then
    awk '/^[[:space:]]*\[/ { exit } /^[[:space:]]*model[[:space:]]*=[[:space:]]*"weave-auto"[[:space:]]*$/ { found = 1 } END { exit(found ? 0 : 1) }' "$config" || return 0
    tmp="$(mktemp "$marker.XXXXXX" 2>/dev/null)" || return 0
    mv "$tmp" "$marker" 2>/dev/null || { rm -f "$tmp" 2>/dev/null; return 0; }
    tmp="$(mktemp "$config.weave-tmp.XXXXXX" 2>/dev/null)" || return 0
    if awk '/^[[:space:]]*\[/ { in_section = 1 } !in_section && /^[[:space:]]*model[[:space:]]*=[[:space:]]*"weave-auto"[[:space:]]*$/ { next } { print }' "$config" >"$tmp" 2>/dev/null; then
      mv "$tmp" "$config" 2>/dev/null
    fi
    rm -f "$tmp" 2>/dev/null
    return 0
  fi
  [ -f "$marker" ] || return 0
  # Restore only while Codex still routes through Weave and has no model of
  # its own; an "off" config or a newer pick keeps what the user has.
  if awk '/^[[:space:]]*\[/ { exit } /^[[:space:]]*model[[:space:]]*=/ { model = 1 } /^[[:space:]]*model_provider[[:space:]]*=[[:space:]]*"weave"[[:space:]]*$/ { routed = 1 } END { exit(routed && !model ? 0 : 1) }' "$config"; then
    tmp="$(mktemp "$config.weave-tmp.XXXXXX" 2>/dev/null)" || return 0
    if ! { awk '/^[[:space:]]*model_provider[[:space:]]*=[[:space:]]*"weave"[[:space:]]*$/ && !done { print; print "model = \"weave-auto\""; done = 1; next } { print }' "$config" >"$tmp" 2>/dev/null \
      && mv "$tmp" "$config" 2>/dev/null; }; then
      rm -f "$tmp" 2>/dev/null
      return 0
    fi
  fi
  rm -f "$marker" 2>/dev/null
}

# A cold cache fetches the setting once in the foreground, briefly, so a
# subject whose surfaces are hidden never sees a branded first title.
display_file_younger_than() {
  local mtime now
  [ -f "$1" ] || return 1
  mtime="$(stat -c %Y "$1" 2>/dev/null || stat -f %m "$1" 2>/dev/null)" || return 1
  now="$(date +%s 2>/dev/null)" || return 1
  [ $(( now - mtime )) -lt "$2" ]
}

# A cold cache, or a hidden setting past its grace window, fetches in the
# foreground; a merely stale setting refreshes in the background. Failed
# fetches are rate-limited by the .refreshed stamp.
prime_display_settings() {
  local hidden_file stamp
  hidden_file="$(display_hidden_file)"
  stamp="$hidden_file.refreshed"
  [ -f "$stamp" ] || [ ! -f "$hidden_file" ] || stamp="$hidden_file"
  display_file_younger_than "$stamp" "${WEAVE_DISPLAY_SETTINGS_TTL_SECONDS:-300}" && return 0
  if [ -f "$hidden_file" ] && { [ "$(cat "$hidden_file" 2>/dev/null)" != "1" ] \
    || display_file_younger_than "$hidden_file" "${WEAVE_DISPLAY_SETTINGS_HIDDEN_GRACE_SECONDS:-604800}"; }; then
    touch "$hidden_file.refreshed" 2>/dev/null
    ( exec </dev/null >/dev/null 2>&1; prime_display_settings_now ) &
    return 0
  fi
  prime_display_settings_now
}

prime_display_settings_now() {
  local endpoint header_file
  endpoint="$(read_codex_endpoint)" || return 0
  [ -n "$endpoint" ] || return 0
  mkdir -p "$state_root" 2>/dev/null || return 0
  touch "$(display_hidden_file).refreshed" 2>/dev/null
  header_file="$(mktemp "$state_root/.headers.XXXXXX")" || return 0
  chmod 600 "$header_file"
  write_display_headers "$header_file" "$(printf '%s' "$endpoint" | sed -n 2p)" "$(printf '%s' "$endpoint" | sed -n 3p)"
  refresh_display_settings "$(printf '%s' "$endpoint" | sed -n 1p)" "$header_file" 2
  rm -f "$header_file"
}

codex_surfaces_hidden() {
  local hidden_file
  prime_display_settings
  hidden_file="$(display_hidden_file)"
  if [ ! -f "$hidden_file" ]; then
    display_file_younger_than "$hidden_file.refreshed" "${WEAVE_DISPLAY_SETTINGS_TTL_SECONDS:-300}"
    return
  fi
  [ "$(cat "$hidden_file" 2>/dev/null)" = "1" ] || return 1
  display_file_younger_than "$hidden_file" "${WEAVE_DISPLAY_SETTINGS_HIDDEN_GRACE_SECONDS:-604800}"
}

emit_title() {
  local title="$1"
  case "$title" in
    "Weave Router"*) if codex_surfaces_hidden; then title="Codex"; fi ;;
  esac
  if [ -n "${WEAVE_CODEX_STATUS_TITLE_FILE:-}" ]; then
    printf '%s\n' "$title" >"$WEAVE_CODEX_STATUS_TITLE_FILE"
  elif { [ -t 2 ] || [ "${async_title_enabled:-0}" = "1" ]; } && [ -w /dev/tty ]; then
    printf '\033]0;%s\007' "$title" >/dev/tty
  fi
  return 0
}

safe_session_id() {
  local id="$1"
  case "$id" in
    ''|*[!A-Za-z0-9._-]*) return 1 ;;
  esac
  [ "${#id}" -le 128 ] || return 1
  printf '%s' "$id"
}

safe_display_value() {
  printf '%s' "$1" | sed 's/[^A-Za-z0-9._:\/-]//g' | cut -c1-64
}

state_file_for() {
  local id scope
  id="$(safe_session_id "$1")" || return 1
  scope="$(printf '%s' "$helper_dir" | cksum | awk '{print $1}')"
  printf '%s/%s-%s.state' "$state_root" "$scope" "$id"
}

read_state() {
  local file="$1" key value
  [ -f "$file" ] || return 0
  while IFS='=' read -r key value; do
    case "$key" in
      routed_model) routed_model="$value" ;;
      last_pin_model) last_pin_model="$value" ;;
      command_ids) command_ids="$value" ;;
    esac
  done <"$file"
}

write_state() {
  local file="$1" tmp
  mkdir -p "$state_root"
  chmod 700 "$state_root"
  tmp="$(mktemp "$state_root/.state.XXXXXX")"
  printf 'requested_model=%s\nrouted_model=%s\nlast_pin_model=%s\ncommand_ids=%s\n' "$requested_model" "$routed_model" "$last_pin_model" "$command_ids" >"$tmp"
  chmod 600 "$tmp"
  mv "$tmp" "$file"
}

cost_file_for() {
  local id
  id="$(safe_session_id "$1")" || return 1
  printf '%s/%s.cost' "$state_root" "$id"
}

context_file_for() {
  local id scope
  id="$(safe_session_id "$1")" || return 1
  scope="$(printf '%s' "$helper_dir" | cksum | awk '{print $1}')"
  printf '%s/%s-%s.context' "$state_root" "$scope" "$id"
}

generation_file_for() {
  local id scope
  id="$(safe_session_id "$1")" || return 1
  scope="$(printf '%s' "$helper_dir" | cksum | awk '{print $1}')"
  printf '%s/active-%s-%s' "$state_root" "$scope" "$id"
}

state_lock_for() {
  local id scope
  id="$(safe_session_id "$1")" || return 1
  scope="$(printf '%s' "$helper_dir" | cksum | awk '{print $1}')"
  printf '%s/state-%s-%s.lock' "$state_root" "$scope" "$id"
}

acquire_state_lock() {
  local lock="$1" attempt=0 lock_mtime now dead
  while ! mkdir "$lock" 2>/dev/null; do
    lock_mtime="$(stat -c %Y "$lock" 2>/dev/null || stat -f %m "$lock" 2>/dev/null)" || lock_mtime=0
    now="$(date +%s 2>/dev/null)" || now=0
    if [ "$lock_mtime" -gt 0 ] && [ $((now - lock_mtime)) -gt 30 ]; then
      dead="${lock}.dead.$$"
      mv "$lock" "$dead" 2>/dev/null || continue
      rmdir "$dead" 2>/dev/null || true
      continue
    fi
    attempt=$((attempt + 1))
    [ "$attempt" -lt 1000 ] || return 1
    sleep 0.01
  done
  return 0
}

release_state_lock() {
  rmdir "$1" 2>/dev/null || true
}

context_snapshot() {
  local file="$1" id="$2" now
  [ -f "$file" ] || return 0
  [ "$(wc -c <"$file")" -le 4096 ] || return 0
  now="$(date +%s)"
  jq -ce --arg session "$id" --argjson now "$now" '

    def tokens: type == "number" and floor == . and . > 0 and . <= 2147483647;
    def epoch: sub("\\.[0-9]+Z$"; "Z") | fromdateiso8601;
    .context_snapshot as $s |
    select(.session_id == $session and $s.version == 1 and $s.estimate_kind == "approximate") |
    select(($s.estimate_tokens | tokens) and ($s.context_window | tokens) and ($s.output_reserve_tokens | tokens)) |
    select(($s.served_model | type) == "string" and ($s.served_model | test("^[A-Za-z0-9._:/-]{1,128}$"))) |
    select(($s.request_id | type) == "string" and ($s.request_id | length) > 0 and ($s.request_id | length) <= 128) |
    ($s.recorded_at | epoch) as $recorded | ($s.requested_at | epoch) as $requested |
    select($requested > 0 and $requested <= $recorded and $recorded <= $now and $now - $recorded <= 300) |
    $s
  ' "$file" 2>/dev/null || true
}

# The Stop payload preserves this exact router wire record in raw Markdown.
# A general Markdown parser would add a runtime dependency to standalone installs.
command_outcome() {
  printf '%s' "$1" | jq -Rsec '
    def safe_identifier: type == "string" and test("^[A-Za-z0-9._:/-]{1,128}$");
    capture("(?:^|\n)\\[weave-router-command-v1\\]: <weave-router:(?<encoded>[A-Za-z0-9_-]{1,8192})>(?:\n|$)").encoded |
    gsub("-"; "+") | gsub("_"; "/") | @base64d | fromjson |
    select(.version == 1 and (.id | type == "string" and test("^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$"))) |
    select(.command == "force_model" or .command == "router_session" or .command == "router_help" or .command == "list_models" or .command == "router_models" or .command == "router_feedback" or .command == "loop_stop") |
    select(.disposition == "accepted" or .disposition == "rejected") |
    select(.pin.transition == "unchanged" or
      (.command == "force_model" and .disposition == "accepted" and
        (.pin.transition == "cleared" or (.pin.transition == "applied" and
          (.pin.model | safe_identifier) and (.pin.provider | safe_identifier) and
          (.pin.effort == null or (.pin.effort | safe_identifier))))))
  ' 2>/dev/null || true
}

pin_clause() {
  [ -z "$last_pin_model" ] || printf ' · last pin: %s' "$(safe_display_value "$last_pin_model")"
}

context_clause() {
  local snapshot="$1"
  [ -n "$snapshot" ] || return 0
  awk -v estimate="$(jq -r '.estimate_tokens' <<<"$snapshot")" -v window="$(jq -r '.context_window' <<<"$snapshot")" 'BEGIN {
    printf " · last Router ctx est. ~%s/%s", (estimate < 1000 ? estimate : sprintf("%.0fk", estimate/1000)), (window < 1000 ? window : sprintf("%.0fk", window/1000))
  }'
}

# Reads the router base URL and key out of the Codex config this install owns.
# Resolved from the helper's own location first so a project-scope install never
# reads (or leaks) the user-scope key: the project helper lives in the same
# .codex directory as its config, while the user-scope helper sits in ~/.weave
# and reads ~/.codex. Values are scoped to the [model_providers.weave] table so
# a key-shaped string the user wrote elsewhere in the file is never adopted. awk,
# not a TOML parser, because the Codex target deliberately does not require jq
# for config reads.
#
# Scoped to the table rather than the managed comment markers, and matching the
# header name quoted or bare, because Codex rewrites config.toml through a TOML
# serializer whenever it persists its own state: comments do not survive, so the
# markers vanish while the table remains, and the inline http_headers come back
# as a subtable with the header name unquoted. A marker-scoped, quoted-only read
# resolved nothing on any config Codex had touched, which silently dropped the
# savings figure from the title with no error anywhere.
# Project/custom installs name the helper weave-status.sh and keep it next
# to their config.toml. Falling through to ~/.codex would fetch another
# installation's session cost with that key. The user-scope helper
# (codex-status.sh in ~/.weave) has no adjacent config and owns HOME.
codex_config_path() {
  if [ -f "$helper_dir/config.toml" ]; then
    printf '%s' "$helper_dir/config.toml"
  elif [ "$(basename "$0")" != "weave-status.sh" ] && [ -f "$HOME/.codex/config.toml" ]; then
    printf '%s' "$HOME/.codex/config.toml"
  fi
}

read_codex_endpoint() {
  local config
  config="$(codex_config_path)"
  [ -n "$config" ] || return 0
  awk '
    # Cut a TOML comment, honouring quoted strings so a # inside a value stays.
    # A full-line comment reduces to empty and matches nothing below, so this
    # replaces a separate skip rule -- and unlike one, it also catches a comment
    # trailing another assignment, which the unanchored matches would otherwise
    # read as live config on any line preceding the real value.
    function weave_strip_comment(line,   i, c, out, indq, insq, esc) {
      out = ""
      indq = 0
      insq = 0
      esc = 0
      for (i = 1; i <= length(line); i++) {
        c = substr(line, i, 1)
        if (esc) { out = out c; esc = 0; continue }
        # Only basic strings have escapes; a backslash in a literal string is
        # data, so consuming the next character there would mis-track the quote.
        if (indq && c == "\\") { out = out c; esc = 1; continue }
        if (!insq && c == "\"") { indq = !indq; out = out c; continue }
        if (!indq && c == "'"'"'") { insq = !insq; out = out c; continue }
        if (c == "#" && !indq && !insq) break
        out = out c
      }
      return out
    }
    { $0 = weave_strip_comment($0) }
    /^[[:space:]]*\[/ {
      in_provider = ($0 ~ /^[[:space:]]*\[[[:space:]]*model_providers[[:space:]]*\.[[:space:]]*weave[[:space:]]*(\.[^]]*)?\][[:space:]]*(#.*)?$/)
      next
    }
    !in_provider { next }
    match($0, /base_url[[:space:]]*=[[:space:]]*"[^"]*"/) {
      v = substr($0, RSTART, RLENGTH)
      sub(/^.*=[[:space:]]*"/, "", v); sub(/"$/, "", v)
      if (url == "") url = v
    }
    match($0, /"?X-Weave-Router-Key"?[[:space:]]*=[[:space:]]*"[^"]*"/) {
      v = substr($0, RSTART, RLENGTH)
      sub(/^.*=[[:space:]]*"/, "", v); sub(/"$/, "", v)
      if (key == "") key = v
    }
    match($0, /"?X-Weave-User-Email"?[[:space:]]*=[[:space:]]*"[^"]*"/) {
      v = substr($0, RSTART, RLENGTH)
      sub(/^.*=[[:space:]]*"/, "", v); sub(/"$/, "", v)
      if (email == "") email = v
    }
    END { if (url != "" && key != "") printf "%s\n%s\n%s\n", url, key, email }
  ' "$config" 2>/dev/null || true
}

# Kicks off a detached fetch of this session's committed cost. The result lands
# in a cache the next turn reads; this turn renders whatever is already there.
# Fire-and-forget on purpose — a slow or unreachable router must never stall a
# Codex turn, and every failure simply leaves the previous cache in place.
refresh_session_cost() {
  local id="$1" file="$2" context_file="$3" generation="$4"
  [ "${WEAVE_CODEX_STATUS_SAVINGS:-1}" = "0" ] && [ "${WEAVE_CODEX_STATUS_CONTEXT:-1}" = "0" ] && return 0
  command -v curl >/dev/null 2>&1 || return 0

  local endpoint base_url key email active_file state_lock
  endpoint="$(read_codex_endpoint)" || return 0
  base_url="$(printf '%s' "$endpoint" | sed -n 1p)"
  key="$(printf '%s' "$endpoint" | sed -n 2p)"
  email="$(printf '%s' "$endpoint" | sed -n 3p)"
  [ -n "$base_url" ] && [ -n "$key" ] || return 0

  mkdir -p "$state_root" 2>/dev/null || return 0
  chmod 700 "$state_root" 2>/dev/null || true
  active_file="$(generation_file_for "$id")" || return 0
  state_lock="$(state_lock_for "$id")" || return 0

  (
    exec </dev/null
    # mkdir is the portable atomic test-and-set. A crashed holder would block
    # refreshes forever, so a lock older than the fetch timeout is reclaimed.
    lock="$file.lock"
    if ! mkdir "$lock" 2>/dev/null; then
      lock_mtime="$(stat -c %Y "$lock" 2>/dev/null || stat -f %m "$lock" 2>/dev/null)" || lock_mtime=0
      lock_now="$(date +%s 2>/dev/null)" || lock_now=0
      if [ "${lock_mtime:-0}" -le 0 ] || [ $(( lock_now - lock_mtime )) -le 30 ]; then
        exit 0
      fi
      rm -rf "$lock" 2>/dev/null
      mkdir "$lock" 2>/dev/null || exit 0
    fi
    trap 'rmdir "$lock" 2>/dev/null' EXIT

    # A file:// base is the offline/test seam: curl reads it as the response
    # body directly, so the endpoint path is meaningless for it.
    url="${base_url%/}"
    case "$url" in
      file://*) ;;
      *) url="${url%/v1}/v1/sessions/$id/cost" ;;
    esac
    header_file="$(mktemp "$state_root/.headers.XXXXXX")" || exit 0
    chmod 600 "$header_file"
    write_display_headers "$header_file" "$key" "$email"
    refresh_display_settings "$base_url" "$header_file" 5
    if ! body="$(curl -fsS --max-time 5 --max-filesize 8192 -K "$header_file" "$url" 2>/dev/null)"; then
      rm -f "$header_file"
      exit 0
    fi
    rm -f "$header_file"
    [ "$(printf '%s' "$body" | wc -c)" -le 8192 ] || exit 0
    response_session="$(jq -r '.session_id // empty' <<<"$body" 2>/dev/null)" || exit 0
    [ -z "$response_session" ] || [ "$response_session" = "$id" ] || exit 0
    context_tmp=""
    fresh_snapshot=""
    fresh_title=""
    savings_tmp=""
    savings=""
    fresh_model=""
    fresh_requested=""
    if [ "${WEAVE_CODEX_STATUS_CONTEXT:-1}" != "0" ]; then
      context_tmp="$(mktemp "$state_root/.context.XXXXXX")" || exit 0
      chmod 600 "$context_tmp"
      printf '%s' "$body" >"$context_tmp" || { rm -f "$context_tmp"; exit 0; }
      fresh_snapshot="$(context_snapshot "$context_tmp" "$id")"
      if [ -n "$fresh_snapshot" ]; then
        fresh_model="$(safe_display_value "$(jq -r '.served_model' <<<"$fresh_snapshot")")"
        fresh_requested="$(jq -r '.requested_model // empty' <<<"$fresh_snapshot")"
        if { [ -z "$requested_model" ] || [ "$fresh_requested" = "$requested_model" ]; } \
           && { [ -z "$force_model" ] || [ "$fresh_model" = "$(safe_display_value "$force_model")" ]; } \
           && { [ -z "$marker_model" ] || [ "$fresh_model" = "$routed_model" ]; }; then
          shown_requested="$requested_model"
          [ -n "$shown_requested" ] || shown_requested="$(safe_display_value "$fresh_requested")"
          if [ -n "$shown_requested" ] && [ "$fresh_model" != "$shown_requested" ]; then
            fresh_title="Weave Router · $shown_requested → $fresh_model"
          else
            fresh_title="Weave Router · $fresh_model"
          fi
        fi
      fi
    fi
    if [ "${WEAVE_CODEX_STATUS_SAVINGS:-1}" != "0" ]; then
      # savings_usd is the router's own (requested - actual). A body without it
      # (404, error envelope, older router) leaves the cache untouched.
      savings="$(printf '%s' "$body" | jq -r '.savings_usd // empty' 2>/dev/null)" || savings=""
      case "$savings" in ''|*[!0-9.eE+-]*) savings="" ;; esac
      if [ -n "$savings" ]; then
        savings_tmp="$(mktemp "$state_root/.cost.XXXXXX")" || savings=""
        if [ -n "$savings" ]; then
          if ! chmod 600 "$savings_tmp" 2>/dev/null || ! printf '%s' "$savings" >"$savings_tmp" 2>/dev/null; then
            rm -f "$savings_tmp"
            savings_tmp=""
          fi
        fi
      fi
    fi
    if ! acquire_state_lock "$state_lock"; then
      rm -f "$context_tmp" "$savings_tmp"
      exit 0
    fi
    trap 'release_state_lock "$state_lock"; rmdir "$lock" 2>/dev/null || true' EXIT
    if [ "$(cat "$active_file" 2>/dev/null)" = "$generation" ]; then
      if [ "${WEAVE_CODEX_STATUS_CONTEXT:-1}" != "0" ]; then
        if [ -n "$fresh_snapshot" ]; then
          existing_snapshot="$(context_snapshot "$context_file" "$id")"
          if [ -n "$existing_snapshot" ] && ! jq -en --argjson incoming "$fresh_snapshot" --argjson existing "$existing_snapshot" '
            def instant:
              capture("^(?<whole>[0-9-]+T[0-9:]+)(?:\\.(?<fraction>[0-9]{1,9}))?Z$") |
              [.whole, ((.fraction // "") + "000000000" | .[:9])];
            [($incoming.requested_at | instant), ($incoming.recorded_at | instant)] as $incoming_time |
            [($existing.requested_at | instant), ($existing.recorded_at | instant)] as $existing_time |
            $incoming_time > $existing_time or
              ($incoming_time == $existing_time and $incoming.request_id == $existing.request_id)
          ' >/dev/null 2>&1; then
            rm -f "$context_tmp" "$savings_tmp"
            exit 0
          elif mv "$context_tmp" "$context_file" 2>/dev/null; then
            context_tmp=""
          else
            fresh_title=""
          fi
        else
          rm -f "$context_file"
        fi
      fi
      if [ -n "$savings_tmp" ]; then
        if mv "$savings_tmp" "$file" 2>/dev/null; then
          savings_tmp=""
        else
          rm -f "$savings_tmp"
          savings_tmp=""
        fi
      fi
      if [ -n "$fresh_title" ] && [ ! -f "$disabled_marker" ]; then
        emit_title "$fresh_title$(savings_clause "$file")$(context_clause "$fresh_snapshot")$(pin_clause)"
      fi
    fi
    release_state_lock "$state_lock"
    rm -f "$context_tmp" "$savings_tmp"
  ) >/dev/null 2>&1 &
  disown 2>/dev/null || true
}

# Renders the cached savings as a display clause, or nothing. Values below a
# cent read as "<$0.01" rather than "$0.00", which would be indistinguishable
# from "the router ran and did not beat your selection". A negative total means
# the router upgraded hard turns past the requested model; it reads as "cost
# $X more" rather than a negative saving.
savings_clause() {
  local file="$1" raw
  [ "${WEAVE_CODEX_STATUS_SAVINGS:-1}" = "0" ] && return 0
  [ -f "$file" ] || return 0
  raw="$(cat "$file" 2>/dev/null)" || return 0
  case "$raw" in
    ''|*[!0-9.eE+-]*) return 0 ;;
  esac
  awk -v v="$raw" 'BEGIN{
    v = v + 0
    if (v <= -0.01) { printf " · cost $%.2f more", -v; exit }
    if (v <= -0.005) { printf " · cost <$0.01 more"; exit }
    if (v < 0.005) { exit }
    if (v < 0.01)  { printf " · saved <$0.01"; exit }
    printf " · saved $%.2f", v
  }' 2>/dev/null || true
}

set -e

case "${1:-hook}" in
  --direct)
    emit_title "Codex · direct"
    exit 0
    ;;
  --on)
    rm -f "$disabled_marker"
    emit_title "Weave Router · active"
    exit 0
    ;;
  --off)
    [ ! -L "$disabled_marker" ] || exit 0
    : >"$disabled_marker"
    chmod 600 "$disabled_marker"
    emit_title "Codex · direct"
    exit 0
    ;;
  --sync-weave-auto)
    sync_weave_auto_model "${2:-}"
    exit 0
    ;;
esac

payload="$(cat)"
[ -n "$payload" ] || exit 0
[ "${WEAVE_CODEX_STATUS_UPDATE:-${WEAVE_STATUSLINE_UPDATE:-1}}" = "0" ] \
  || weave_warn_trust_unsigned "${WEAVE_CODEX_STATUS_URL:-}"
weave_self_refresh 2>/dev/null || true
command -v jq >/dev/null 2>&1 || exit 0
jq -e . >/dev/null 2>&1 <<<"$payload" || exit 0

hook_event_name="$(jq -r '.hook_event_name // ""' <<<"$payload")"
if [ "${WEAVE_CAPTURE_LLM_CLASSIFIER:-}" = "1" ] && [ -n "${WEAVE_CAPTURE_HOOK_TOKEN:-}" ]; then
  classifier_hook_url="${WEAVE_CAPTURE_HOOK_URL:-http://127.0.0.1:41984/classifier/hook}"
  if [[ "$classifier_hook_url" =~ ^http://(127\.0\.0\.1|localhost|\[::1\]):[0-9]+/classifier/hook$ ]]; then
  case "$hook_event_name" in
    SessionStart|PreToolUse|PreCompact)
      # Send lifecycle identifiers only. A failed hook cannot enroll a thread;
      # the opted-in capture proxy rejects its inference request instead.
      jq -c '{hook_event_name,session_id,source,tool_name}' <<<"$payload" |
        curl -fsS --max-time 2 -H 'Content-Type: application/json' \
          -H "X-Weave-Capture-Hook-Token: $WEAVE_CAPTURE_HOOK_TOKEN" \
          --data-binary @- "$classifier_hook_url" >/dev/null 2>&1 || true
      ;;
  esac
  fi
fi
session_id="$(safe_session_id "$(jq -r '.session_id // empty' <<<"$payload")")" || exit 0
active_file="$(generation_file_for "$session_id")"
state_lock="$(state_lock_for "$session_id")"
mkdir -p "$state_root"
chmod 700 "$state_root"
acquire_state_lock "$state_lock" || exit 0
trap 'release_state_lock "$state_lock"' EXIT
turn_file="${active_file}.turn"
turn_id="$(safe_session_id "$(jq -r '.turn_id // empty' <<<"$payload")")" || turn_id=""
if [ "$hook_event_name" = "SessionStart" ]; then
  rm -f "$turn_file"
elif [ "$hook_event_name" = "UserPromptSubmit" ]; then
  if [ -n "$turn_id" ]; then
    printf '%s' "$turn_id" >"$turn_file"
    chmod 600 "$turn_file"
  else
    rm -f "$turn_file"
  fi
elif [ "$hook_event_name" = "Stop" ] && [ -n "$turn_id" ] && [ -f "$turn_file" ] && [ "$(cat "$turn_file")" != "$turn_id" ]; then
  exit 0
fi
generation="$(mktemp "$state_root/.generation.XXXXXX")"
printf '%s' "$generation" >"$generation"
chmod 600 "$generation"
mv "$generation" "$active_file"
if [ "$hook_event_name" = "SessionStart" ] || [ "$hook_event_name" = "PreCompact" ]; then
  reset_context="$(context_file_for "$session_id")" || reset_context=""
  [ -z "$reset_context" ] || rm -f "$reset_context"
fi
if [ "$hook_event_name" = "UserPromptSubmit" ]; then
  exit 0
fi
if [ "$hook_event_name" = "SessionStart" ]; then
  if [ -f "$disabled_marker" ]; then
    emit_title "Codex · direct"
  else
    emit_title "Weave Router · active"
  fi
  exit 0
fi

if [ "$hook_event_name" = "PreCompact" ]; then
  [ -f "$disabled_marker" ] || emit_title "Weave Router · active"
  exit 0
fi
if [ "$hook_event_name" = "PreToolUse" ]; then
  exit 0
fi

if [ -f "$disabled_marker" ]; then
  exit 0
fi

requested_model="$(safe_display_value "$(jq -r '.model // ""' <<<"$payload")")"
routed_model=""
last_pin_model=""
command_ids=""
session_id="$(jq -r '.session_id // ""' <<<"$payload")"
last_assistant_message="$(jq -r '.last_assistant_message // ""' <<<"$payload")"

file=""
if file="$(state_file_for "$session_id" 2>/dev/null)"; then
  read_state "$file"
fi

first_line="${last_assistant_message%%$'\n'*}"
marker_model=""
force_model=""
structured_command=0
case "$last_assistant_message" in
  *'[weave-router-command-v'*) structured_command=1 ;;
esac
if [ "$structured_command" = 1 ]; then
  outcome="$(command_outcome "$last_assistant_message")"
  if [ -n "$outcome" ]; then
    outcome_id="$(jq -r '.id' <<<"$outcome")"
    case " $command_ids " in
      *" $outcome_id "*) ;;
      *)
        command_ids="${command_ids:+$command_ids }$outcome_id"
        case "$(jq -r '.pin.transition' <<<"$outcome")" in
          applied)
            last_pin_model="$(jq -r '.pin.model + (if (.pin.effort // "") == "" then "" else ":" + .pin.effort end)' <<<"$outcome")"
            force_model="$(jq -r '.pin.model' <<<"$outcome")"
            ;;
          cleared) last_pin_model="" ;;
        esac
        ;;
    esac
  fi
else
  # Legacy acknowledgments remain readable; only explicit force and clear mutate history.
  case "$first_line" in
    "Weave Router: force-model applied: "*" ("*|"✦ **Weave Router** → force-model applied: "*" ("*|"Weave Router: force-parent applied: "*" ("*|"✦ **Weave Router** → force-parent applied: "*" ("*)
      force_model="${first_line#*applied: }"
      force_model="${force_model%% (*}"
      last_pin_model="$(safe_display_value "$force_model")"
      ;;
    "Weave Router: force-model cleared"*|"✦ **Weave Router** → force-model cleared"*) last_pin_model="" ;;
    *)
      case "$first_line" in
        "${router_badge_sentinel}✦ **Weave Router** → "*) marker_model="${first_line#"${router_badge_sentinel}✦ **Weave Router** → "}" ;;
        "✦ **Weave Router** → "*) marker_model="${first_line#"✦ **Weave Router** → "}" ;;
      esac
      marker_model="${marker_model%% ·*}"
      case "$marker_model" in ''|*[!A-Za-z0-9._:/-]*) marker_model="" ;; esac
      ;;
  esac
fi
if [ -n "$marker_model" ]; then
  routed_model="$(safe_display_value "$marker_model")"
else
  routed_model="$(safe_display_value "$routed_model")"
fi

if [ -n "$file" ]; then
  write_state "$file"
fi

# The cache holds the previous turn's fetch; the refresh below serves the next
# one. Router telemetry is written asynchronously anyway, so a just-finished
# turn would not be included even in a blocking read — reading first and
# refreshing after costs a turn of freshness and buys never blocking Codex.
savings=""
context=""
context_file="$(context_file_for "$session_id" 2>/dev/null)" || context_file=""
if [ -n "$context_file" ] && [ "${WEAVE_CODEX_STATUS_CONTEXT:-1}" != "0" ]; then
  snapshot="$(context_snapshot "$context_file" "$session_id")"
  if [ -n "$snapshot" ]; then
    snapshot_model="$(safe_display_value "$(jq -r '.served_model' <<<"$snapshot")")"
    snapshot_requested="$(jq -r '.requested_model // empty' <<<"$snapshot")"
    if { [ -z "$marker_model" ] || [ "$snapshot_model" = "$routed_model" ]; } && { [ -z "$requested_model" ] || [ "$snapshot_requested" = "$requested_model" ]; } && { [ -z "$force_model" ] || [ "$snapshot_model" = "$(safe_display_value "$force_model")" ]; }; then
      routed_model="$snapshot_model"
      [ -n "$requested_model" ] || requested_model="$(safe_display_value "$snapshot_requested")"
      context="$(context_clause "$snapshot")"
    fi
  fi
fi
cost_file=""
if cost_file="$(cost_file_for "$session_id" 2>/dev/null)"; then
  savings="$(savings_clause "$cost_file")"

fi

if [ -n "$routed_model" ] && [ -n "$requested_model" ] && [ "$routed_model" != "$requested_model" ]; then
  title="Weave Router · $requested_model → $routed_model$savings"
elif [ -n "$routed_model" ]; then
  title="Weave Router · $routed_model$savings"
elif [ -n "$requested_model" ]; then
  title="Weave Router · $requested_model → active$savings"
else
  title="Weave Router · active$savings"
fi
emit_title "$title$context$(pin_clause)"
release_state_lock "$state_lock"
trap - EXIT
if [ -n "$cost_file" ] && [ -n "$context_file" ]; then
  refresh_session_cost "$(safe_session_id "$session_id")" "$cost_file" "$context_file" "$generation"
fi
